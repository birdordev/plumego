package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
)

var ErrGatewayOriginInUse = errors.New("configured gateway still uses the loopback origin")

func CheckGatewayOriginUnused(ctx context.Context, profile string, port int) error {
	gateway, err := LoadGateway(profile)
	if err != nil {
		return err
	}
	body, _, err := gateway.readCaddyApps(ctx)
	if err != nil {
		return err
	}
	var apps struct {
		HTTP map[string]any `json:"http"`
	}
	if err := json.Unmarshal(body, &apps); err != nil {
		return err
	}
	return checkCaddyOrigin(apps.HTTP, port)
}

func checkCaddyOrigin(value any, targetPort int) error {
	switch config := value.(type) {
	case map[string]any:
		if config["handler"] == "reverse_proxy" {
			if err := checkCaddyProxy(config, targetPort); err != nil {
				return err
			}
		}
		for _, child := range config {
			if err := checkCaddyOrigin(child, targetPort); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range config {
			if err := checkCaddyOrigin(child, targetPort); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkCaddyProxy(config map[string]any, targetPort int) error {
	if config["dynamic_upstreams"] != nil {
		return errors.New("cannot verify dynamic gateway upstreams")
	}
	upstreams, ok := config["upstreams"].([]any)
	if !ok || len(upstreams) == 0 {
		return errors.New("cannot verify gateway upstreams")
	}
	for _, raw := range upstreams {
		upstream, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid gateway upstream")
		}
		dial, ok := upstream["dial"].(string)
		if !ok || strings.ContainsAny(dial, "{}") {
			return errors.New("cannot verify gateway upstream address")
		}
		if strings.HasPrefix(dial, "unix/") {
			continue
		}
		for _, prefix := range []string{"tcp/", "tcp4/", "tcp6/"} {
			if address, found := strings.CutPrefix(dial, prefix); found {
				dial = address
				break
			}
		}
		_, port, err := net.SplitHostPort(dial)
		if err != nil {
			return errors.New("cannot verify gateway upstream address")
		}
		numeric, err := strconv.Atoi(port)
		if err != nil || numeric < 1 || numeric > 65535 {
			return errors.New("cannot verify gateway upstream port")
		}
		if numeric == targetPort {
			return ErrGatewayOriginInUse
		}
	}
	return nil
}
