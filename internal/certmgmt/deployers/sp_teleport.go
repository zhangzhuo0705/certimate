package deployers

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/certimate-go/certimate/internal/domain"
	"github.com/certimate-go/certimate/internal/teleport"
	"github.com/certimate-go/certimate/pkg/core"
	sshimpl "github.com/certimate-go/certimate/pkg/core/deployer/providers/ssh"
	xmaps "github.com/certimate-go/certimate/pkg/utils/maps"
)

type teleportDeployer struct {
	accessID     string
	accessConfig map[string]any
	target       teleportTarget
	sshConfig    sshimpl.DeployerConfig
	logger       *slog.Logger
}

type teleportTarget struct {
	Cluster string `json:"cluster"`
	NodeID  string `json:"nodeId"`
	Login   string `json:"login"`
}

var _ core.Deployer = (*teleportDeployer)(nil)

func init() {
	Registries.MustRegister(domain.DeploymentProviderTypeTeleport, func(options *ProviderFactoryOptions) (core.Deployer, error) {
		if options.ProviderAccessID == "" {
			return nil, fmt.Errorf("Teleport Access is required")
		}
		var target teleportTarget
		if err := xmaps.Populate(options.ProviderExtendedConfig, &target); err != nil {
			return nil, fmt.Errorf("read Teleport target: %w", err)
		}
		if target.Cluster == "" || target.NodeID == "" || target.Login == "" {
			return nil, fmt.Errorf("Teleport cluster, node and Linux login are required")
		}
		return &teleportDeployer{
			accessID:     options.ProviderAccessID,
			accessConfig: options.ProviderAccessConfig,
			target:       target,
			logger:       slog.Default(),
			sshConfig: sshimpl.DeployerConfig{
				UseSCP:                       xmaps.GetBool(options.ProviderExtendedConfig, "useSCP"),
				UseREPL:                      xmaps.GetBool(options.ProviderExtendedConfig, "useREPL"),
				PreCommand:                   xmaps.GetString(options.ProviderExtendedConfig, "preCommand"),
				PostCommand:                  xmaps.GetString(options.ProviderExtendedConfig, "postCommand"),
				FileFormat:                   xmaps.GetOrDefaultString(options.ProviderExtendedConfig, "fileFormat", sshimpl.FILE_FORMAT_PEM),
				FilePathForKey:               xmaps.GetString(options.ProviderExtendedConfig, "filePathForKey"),
				FilePathForCrt:               xmaps.GetString(options.ProviderExtendedConfig, "filePathForCrt"),
				FilePathForCrtOnlyServer:     xmaps.GetString(options.ProviderExtendedConfig, "filePathForCrtOnlyServer"),
				FilePathForCrtOnlyIntermedia: xmaps.GetString(options.ProviderExtendedConfig, "filePathForCrtOnlyIntermedia"),
				PfxPassword:                  xmaps.GetString(options.ProviderExtendedConfig, "pfxPassword"),
				PfxEncoder:                   xmaps.GetString(options.ProviderExtendedConfig, "pfxEncoder"),
				JksAlias:                     xmaps.GetString(options.ProviderExtendedConfig, "jksAlias"),
				JksKeypass:                   xmaps.GetString(options.ProviderExtendedConfig, "jksKeypass"),
				JksStorepass:                 xmaps.GetString(options.ProviderExtendedConfig, "jksStorepass"),
			},
		}, nil
	})
}

func (d *teleportDeployer) SetLogger(logger *slog.Logger) {
	if logger != nil {
		d.logger = logger
	}
}

func (d *teleportDeployer) Deploy(ctx context.Context, certPEM, keyPEM string) (*core.DeployerDeployResult, error) {
	client, err := teleport.Connect(ctx, d.accessID, d.accessConfig)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()

	sshClient, err := client.DialNode(ctx, d.target.Cluster, d.target.NodeID, d.target.Login)
	if err != nil {
		return nil, err
	}
	defer sshClient.Close()
	sshDeployer, err := sshimpl.NewDeployer(&d.sshConfig)
	if err != nil {
		return nil, err
	}
	sshDeployer.SetLogger(d.logger)
	sshDeployer.SetClient(sshClient)
	return sshDeployer.Deploy(ctx, certPEM, keyPEM)
}
