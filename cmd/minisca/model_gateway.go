package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/modelproxy"
	"github.com/impself/minisca/internal/store"
)

// newModelGatewayFlagSet 构造 model-gateway 的参数集；解析与帮助输出共用。
func newModelGatewayFlagSet() (*flag.FlagSet, *string) {
	fs := newCommandFlagSet("model-gateway")
	addr := fs.String("addr", ":8081", "受控模型网关监听地址")
	return fs, addr
}

func runModelGateway(args []string) error {
	fs, addr := newModelGatewayFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp("model-gateway")
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return errUsage
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	staticLLM, staticErr := cfg.ResolveLLM()
	var st *store.Store
	if dsn := cfg.ResolveDSN(); dsn != "" {
		connectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st, err = store.Connect(connectCtx, dsn)
		cancel()
		if err != nil {
			return fmt.Errorf("连接模型网关数据库失败: %w", err)
		}
		defer st.Close()
	}
	if st == nil && staticErr != nil {
		return staticErr
	}

	proxyCfg := modelproxy.Config{
		GatewayToken: strings.TrimSpace(os.Getenv("MINISCA_GATEWAY_TOKEN")),
		Timeout:      time.Duration(staticLLM.Timeout) * time.Second,
	}
	if st != nil {
		proxyCfg.ResolveUpstream = func(ctx context.Context) (modelproxy.Upstream, error) {
			return resolveGatewayUpstream(ctx, st, staticLLM, staticErr == nil)
		}
		proxyCfg.ResolveProfile = func(ctx context.Context, profileID string) (modelproxy.Upstream, error) {
			return resolveGatewayProfile(ctx, st, staticLLM, staticErr == nil, profileID)
		}
	} else {
		proxyCfg.UpstreamBaseURL = staticLLM.BaseURL
		proxyCfg.UpstreamAPIKey = staticLLM.APIKey
		proxyCfg.UpstreamModel = staticLLM.Model
	}
	handler, err := modelproxy.NewHandler(proxyCfg)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("model-gateway listening on %s\n", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return <-errCh
	}
}

func resolveGatewayUpstream(ctx context.Context, st *store.Store, base config.LLMConfig, hasStatic bool) (modelproxy.Upstream, error) {
	active, err := st.ActiveModelProfile(ctx)
	if err != nil {
		return modelproxy.Upstream{}, err
	}
	if active == nil {
		return buildStaticUpstream(base, hasStatic)
	}
	return buildProfileUpstream(*active, base)
}

func resolveGatewayProfile(ctx context.Context, st *store.Store, base config.LLMConfig, hasStatic bool, profileID string) (modelproxy.Upstream, error) {
	if strings.TrimSpace(profileID) == "" {
		return buildStaticUpstream(base, hasStatic)
	}
	profile, err := st.GetModelProfile(ctx, profileID)
	if err != nil {
		return modelproxy.Upstream{}, err
	}
	if !profile.Enabled {
		return modelproxy.Upstream{}, errors.New("指定的模型配置已禁用")
	}
	return buildProfileUpstream(profile, base)
}

func buildStaticUpstream(base config.LLMConfig, hasStatic bool) (modelproxy.Upstream, error) {
	if !hasStatic {
		return modelproxy.Upstream{}, errors.New("未配置数据库生效模型且网关缺少静态上游配置")
	}
	return modelproxy.Upstream{
		BaseURL: base.BaseURL,
		APIKey:  base.APIKey,
		Model:   base.Model,
		Timeout: time.Duration(base.Timeout) * time.Second,
	}, nil
}

func buildProfileUpstream(profile store.ModelProfile, base config.LLMConfig) (modelproxy.Upstream, error) {
	up := modelproxy.Upstream{
		ProfileID: profile.ID,
		BaseURL:   base.BaseURL,
		APIKey:    base.APIKey,
		Model:     base.Model,
		Timeout:   time.Duration(base.Timeout) * time.Second,
	}
	if strings.TrimSpace(profile.BaseURL) != "" {
		up.BaseURL = profile.BaseURL
	}
	if strings.TrimSpace(profile.Model) != "" {
		up.Model = profile.Model
	}
	if profile.TimeoutSeconds > 0 {
		up.Timeout = time.Duration(profile.TimeoutSeconds) * time.Second
	}
	if strings.TrimSpace(profile.APIKey) != "" {
		up.APIKey = profile.APIKey
	} else if strings.TrimSpace(profile.BaseURL) != "" && !app.SameBaseURL(profile.BaseURL, base.BaseURL) {
		return modelproxy.Upstream{}, errors.New("生效模型配置未填写专属 API Key 且地址与网关默认上游不同，拒绝复用默认密钥")
	}
	return up, nil
}
