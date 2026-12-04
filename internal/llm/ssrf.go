package llm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ErrDisallowedURL 表示模型服务地址不合法或命中 SSRF 拦截规则。
var ErrDisallowedURL = errors.New("disallowed llm base url")

// ValidateBaseURL 在入口层校验模型服务地址：只允许 http/https、禁止凭据段与
// 云元数据/链路本地/未指定地址，默认拒绝未显式白名单放行的私网地址。
func ValidateBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("%w: empty url", ErrDisallowedURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDisallowedURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported scheme %q", ErrDisallowedURL, u.Scheme)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrDisallowedURL)
	}
	if u.Fragment != "" {
		return fmt.Errorf("%w: fragment not allowed", ErrDisallowedURL)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrDisallowedURL)
	}
	if ip := net.ParseIP(host); ip != nil {
		if err := checkTargetIP(host, ip, false); err != nil {
			return err
		}
	}
	return nil
}

func newTransport(allowGatewayPrivate bool) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if err := checkTargetIP(host, ipAddr.IP, allowGatewayPrivate); err != nil {
					return nil, err
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}
}

var (
	defaultTransport = newTransport(false)
	gatewayTransport = newTransport(true)
)

func checkTargetIP(host string, ip net.IP, allowGatewayPrivate bool) error {
	// 云元数据（169.254.0.0/16、fe80::/10）、未指定地址与多播地址任何情况下均禁止访问。
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("%w: blocked address %s", ErrDisallowedURL, ip.String())
	}
	if ip.IsPrivate() {
		if allowGatewayPrivate || allowPrivateLLM(host) {
			return nil
		}
		return fmt.Errorf("%w: private address %s requires explicit allowlist (MINISCA_ALLOWED_LLM_HOSTS or MINISCA_ALLOW_PRIVATE_LLM=1)", ErrDisallowedURL, ip.String())
	}
	return nil
}

func allowPrivateLLM(host string) bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MINISCA_ALLOW_PRIVATE_LLM")), "1") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("MINISCA_ALLOW_PRIVATE_LLM")), "true") {
		return true
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if gw := strings.TrimSpace(os.Getenv("MINISCA_MODEL_GATEWAY_URL")); gw != "" {
		if u, err := url.Parse(gw); err == nil && strings.EqualFold(u.Hostname(), host) {
			return true
		}
	}
	for _, entry := range strings.Split(os.Getenv("MINISCA_ALLOWED_LLM_HOSTS"), ",") {
		if strings.EqualFold(strings.TrimSpace(entry), host) && host != "" {
			return true
		}
	}
	return false
}
