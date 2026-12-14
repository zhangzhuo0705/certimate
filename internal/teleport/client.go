package teleport

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"strings"
	"sync"

	apiclient "github.com/gravitational/teleport/api/client"
	proxyclient "github.com/gravitational/teleport/api/client/proxy"
	"github.com/gravitational/teleport/api/client/webclient"
	"github.com/gravitational/teleport/api/defaults"
	"github.com/gravitational/teleport/api/types"
	"github.com/gravitational/teleport/lib/tbot/bot"
	"github.com/gravitational/teleport/lib/tbot/bot/connection"
	"github.com/gravitational/teleport/lib/tbot/identity"
	"github.com/gravitational/teleport/lib/tbot/services/clientcredentials"
	"golang.org/x/crypto/ssh"
)

type credentials struct {
	built         chan struct{}
	identityReady <-chan struct{}
	clientcredentials.UnstableConfig
	generator *identity.Generator
	refreshMu sync.Mutex
	output    bot.OneShotService
	auth      *apiclient.Client
}

type Cluster struct {
	Name string `json:"name"`
}

type Node struct {
	ID       string            `json:"id"`
	Hostname string            `json:"hostname"`
	Address  string            `json:"address"`
	Labels   map[string]string `json:"labels,omitempty"`
}

// Client connects through a single Teleport Proxy using renewable Bot credentials.
type Client struct {
	proxy   *proxyclient.Client
	creds   *credentials
	root    string
	routed  *identity.Facade
	cluster string
}

func NewClient(ctx context.Context, proxyAddress string, creds *credentials) (*Client, error) {
	if proxyAddress == "" || creds == nil {
		return nil, fmt.Errorf("Teleport proxy and Bot credentials are required")
	}
	facade, err := creds.Facade()
	if err != nil {
		return nil, err
	}
	sshConfig, err := creds.SSHClientConfig()
	if err != nil {
		return nil, err
	}
	root := facade.Get().ClusterName
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	for _, ca := range facade.Get().TLSCACertsBytes {
		pool.AppendCertsFromPEM(ca)
	}
	ping, err := webclient.Ping(&webclient.Config{Context: ctx, ProxyAddr: proxyAddress, Pool: pool})
	if err != nil {
		return nil, fmt.Errorf("ping Teleport proxy: %w", err)
	}
	sshAddress, err := (&connection.ProxyPong{PingResponse: ping}).ProxySSHAddr()
	if err != nil {
		return nil, fmt.Errorf("resolve Teleport proxy SSH address: %w", err)
	}
	proxyHost, _, err := net.SplitHostPort(sshAddress)
	if err != nil {
		return nil, err
	}
	upgradeRequired := false
	if ping.Proxy.TLSRoutingEnabled {
		upgradeRequired = apiclient.IsALPNConnUpgradeRequired(ctx, sshAddress, false)
	}
	proxy, err := proxyclient.NewClient(ctx, proxyclient.ClientConfig{
		ProxyAddress:            sshAddress,
		TLSRoutingEnabled:       ping.Proxy.TLSRoutingEnabled,
		ALPNConnUpgradeRequired: upgradeRequired,
		TLSConfigFunc: func(cluster string) (*tls.Config, error) {
			cfg, err := facade.TLSConfig()
			if err != nil {
				return nil, err
			}
			cfg.ServerName = proxyHost
			cfg.NextProtos = nil
			return cfg, nil
		},
		SSHConfig: sshConfig,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to Teleport proxy: %w", err)
	}
	return &Client{proxy: proxy, creds: creds, root: root}, nil
}

func (c *Client) Close() error { return c.proxy.Close() }

// Each discovery or deployment request owns one Client and one target cluster.
func (c *Client) target(ctx context.Context, cluster string) (*identity.Facade, error) {
	root, err := c.creds.Facade()
	if err != nil || cluster == c.root {
		return root, err
	}
	if c.cluster == cluster && c.routed != nil {
		return c.routed, nil
	}
	lifetime := bot.DefaultCredentialLifetime
	id, err := c.creds.generator.Generate(ctx, identity.WithCurrentIdentityFacade(root), identity.WithRouteToCluster(cluster), identity.WithLifetime(lifetime.TTL, lifetime.RenewalInterval))
	if err != nil {
		return nil, err
	}
	cas, err := c.creds.auth.GetCertAuthorities(ctx, types.HostCA, false)
	if err != nil {
		return nil, err
	}
	for _, ca := range cas {
		if ca.GetClusterName() != cluster {
			continue
		}
		id.TLSCAPool = x509.NewCertPool()
		for _, pair := range ca.GetTrustedTLSKeyPairs() {
			id.TLSCAPool.AppendCertsFromPEM(pair.Cert)
		}
		id.SSHHostCheckers = nil
		for _, pair := range ca.GetTrustedSSHKeyPairs() {
			key, _, _, _, err := ssh.ParseAuthorizedKey(pair.PublicKey)
			if err != nil {
				return nil, err
			}
			id.SSHHostCheckers = append(id.SSHHostCheckers, key)
		}
		if len(id.SSHHostCheckers) == 0 {
			break
		}
		c.cluster = cluster
		c.routed = identity.NewFacade(false, false, id)
		return c.routed, nil
	}
	return nil, fmt.Errorf("missing host CA for Teleport cluster %q", cluster)
}

func (c *Client) api(ctx context.Context, cluster string) (*apiclient.Client, error) {
	cfg, err := c.proxy.ClientConfig(ctx, cluster)
	if err != nil {
		return nil, err
	}
	facade, err := c.target(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cfg.Credentials = []apiclient.Credentials{facade}
	return apiclient.New(ctx, cfg)
}

func (c *Client) Clusters(ctx context.Context) ([]Cluster, error) {
	api, err := c.api(ctx, c.root)
	if err != nil {
		return nil, err
	}
	defer api.Close()
	remote, err := api.GetRemoteClusters(ctx)
	if err != nil {
		return nil, err
	}
	clusters := []Cluster{{Name: c.root}}
	for _, cluster := range remote {
		clusters = append(clusters, Cluster{Name: cluster.GetName()})
	}
	return clusters, nil
}

func (c *Client) Nodes(ctx context.Context, cluster string) ([]Node, error) {
	if cluster == "" {
		return nil, fmt.Errorf("Teleport cluster is required")
	}
	api, err := c.api(ctx, cluster)
	if err != nil {
		return nil, err
	}
	defer api.Close()
	servers, err := api.GetNodes(ctx, defaults.Namespace)
	if err != nil {
		return nil, err
	}
	nodes := make([]Node, 0, len(servers))
	for _, server := range servers {
		switch strings.ToLower(server.GetAllLabels()["os"]) {
		case "windows", "darwin", "macos", "freebsd", "openbsd", "netbsd", "solaris":
			continue
		}
		nodes = append(nodes, Node{ID: server.GetName(), Hostname: server.GetHostname(), Address: server.GetAddr(), Labels: server.GetStaticLabels()})
	}
	return nodes, nil
}

// DialNode verifies the exact selected node still exists before opening SSH.
func (c *Client) DialNode(ctx context.Context, cluster, nodeID, login string) (*ssh.Client, error) {
	if cluster == "" || nodeID == "" || login == "" {
		return nil, fmt.Errorf("Teleport cluster, node ID and Linux login are required")
	}
	nodes, err := c.Nodes(ctx, cluster)
	if err != nil {
		return nil, err
	}
	found := false
	for _, node := range nodes {
		if node.ID == nodeID {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("Teleport node %q no longer exists in cluster %q or is not accessible", nodeID, cluster)
	}
	target, err := c.target(ctx, cluster)
	if err != nil {
		return nil, err
	}
	sshConfig, err := target.SSHClientConfig()
	if err != nil {
		return nil, err
	}
	sshConfig.User = login
	address := net.JoinHostPort(nodeID, "0")
	conn, _, err := c.proxy.DialHost(ctx, address, cluster, nil)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	sshConn, channels, requests, err := ssh.NewClientConn(conn, address, sshConfig)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("authenticate to Teleport node: %w", err)
	}
	client := ssh.NewClient(sshConn, channels, requests)
	session, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}
	defer session.Close()
	output, err := session.Output("uname -s")
	if err != nil || strings.TrimSpace(string(output)) != "Linux" {
		client.Close()
		return nil, fmt.Errorf("cannot confirm Linux on Teleport node %q using uname -s", nodeID)
	}
	return client, nil
}
