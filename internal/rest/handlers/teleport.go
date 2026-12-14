package handlers

import (
	"context"
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"

	"github.com/certimate-go/certimate/internal/domain"
	"github.com/certimate-go/certimate/internal/repository"
	"github.com/certimate-go/certimate/internal/rest/resp"
	"github.com/certimate-go/certimate/internal/teleport"
)

type TeleportHandler struct {
	accessRepo *repository.AccessRepository
}

func NewTeleportHandler(router *router.RouterGroup[*core.RequestEvent], accessRepo *repository.AccessRepository) {
	handler := &TeleportHandler{accessRepo: accessRepo}
	group := router.Group("/teleport")
	group.POST("/ping", func(e *core.RequestEvent) error {
		var body struct {
			ProxyAddress string `json:"proxyAddress"`
		}
		if err := e.BindBody(&body); err != nil {
			return resp.Err(e, err)
		}
		cluster, err := teleport.Ping(e.Request.Context(), body.ProxyAddress)
		if err != nil {
			return resp.Err(e, err)
		}
		return resp.Ok(e, cluster)
	})
	group.POST("/{accessId}/refresh", handler.refresh)
	group.GET("/{accessId}/clusters", handler.clusters)
	group.GET("/{accessId}/nodes", handler.nodes)
}

func (handler *TeleportHandler) connect(e *core.RequestEvent) (*teleport.Client, error) {
	access, err := handler.accessRepo.GetById(e.Request.Context(), e.Request.PathValue("accessId"))
	if err != nil {
		return nil, err
	}
	if access.Provider != string(domain.AccessProviderTypeTeleport) {
		return nil, fmt.Errorf("the selected Access is not a Teleport Access")
	}
	return teleport.Connect(e.Request.Context(), access.Id, access.Config)
}

func (handler *TeleportHandler) clusters(e *core.RequestEvent) error {
	ctx, cancel := context.WithTimeout(e.Request.Context(), teleport.AccessTimeout)
	defer cancel()
	e.Request = e.Request.WithContext(ctx)
	client, err := handler.connect(e)
	if err != nil {
		return resp.Err(e, err)
	}
	defer client.Close()
	clusters, err := client.Clusters(e.Request.Context())
	if err != nil {
		return resp.Err(e, err)
	}
	return resp.Ok(e, clusters)
}

func (handler *TeleportHandler) nodes(e *core.RequestEvent) error {
	cluster := e.Request.URL.Query().Get("cluster")
	if cluster == "" {
		return resp.Err(e, fmt.Errorf("Teleport cluster is required"))
	}
	client, err := handler.connect(e)
	if err != nil {
		return resp.Err(e, err)
	}
	defer client.Close()
	nodes, err := client.Nodes(e.Request.Context(), cluster)
	if err != nil {
		return resp.Err(e, err)
	}
	return resp.Ok(e, nodes)
}

func (handler *TeleportHandler) refresh(e *core.RequestEvent) error {
	ctx, cancel := context.WithTimeout(e.Request.Context(), teleport.AccessTimeout)
	defer cancel()
	access, err := handler.accessRepo.GetById(ctx, e.Request.PathValue("accessId"))
	if err != nil {
		return resp.Err(e, err)
	}
	if access.Provider != string(domain.AccessProviderTypeTeleport) {
		return resp.Err(e, fmt.Errorf("expected Teleport access"))
	}
	logins, err := teleport.Refresh(ctx, access.Id, access.Config)
	if err != nil {
		return resp.Err(e, err)
	}
	return resp.Ok(e, logins)
}
