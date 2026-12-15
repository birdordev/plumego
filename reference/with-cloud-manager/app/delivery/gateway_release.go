package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
)

var ErrGatewayReleaseIneligible = errors.New("gateway release must add, update, or adopt eligible site routes")

type GatewayReleaseChange struct {
	Domain string            `json:"domain"`
	Action string            `json:"action"`
	Diff   *GatewayRouteDiff `json:"diff,omitempty"`
}

func ValidGatewayReleaseChanges(changes []GatewayReleaseChange) bool {
	if len(changes) == 0 || len(changes) > 24 {
		return false
	}
	adopting := changes[0].Action == "adopt"
	for index, change := range changes {
		if !validDomain(change.Domain) || index > 0 && changes[index-1].Domain >= change.Domain {
			return false
		}
		if adopting {
			if change.Action != "adopt" || change.Diff != nil {
				return false
			}
		} else if (change.Action != "add" && change.Action != "update") ||
			(change.Diff == nil) != (changes[0].Diff == nil) || change.Diff != nil && !change.Diff.valid(change.Action) {
			return false
		}
	}
	return true
}

func GatewayReleaseIntentFingerprint(artifact, baseline string) string {
	return sum([]byte("site-gateway\x00" + artifact + "\x00" + baseline))
}

func (g *Gateway) ReleaseCandidate() (GatewayIntent, error) {
	if (g.profile.Lifecycle != "" && g.profile.Lifecycle != "adopt") || g.profile.Retirement != nil || len(g.sites) == 0 {
		return GatewayIntent{}, ErrGatewayReleaseIneligible
	}
	return g.fingerprint(""), nil
}

// PlanRelease 返回路由变更和受审批约束的项目后端。
func (g *Gateway) PlanRelease(ctx context.Context) (GatewayIntent, []GatewayReleaseChange, []GatewayProjectOrigin, error) {
	if _, err := g.ReleaseCandidate(); err != nil {
		return GatewayIntent{}, nil, nil, err
	}
	var changes []GatewayReleaseChange
	intent, origins, err := g.plan(ctx, func(current []byte) error {
		var err error
		changes, err = gatewayReleaseChanges(current, g.routes, g.profile.Lifecycle == "adopt")
		return err
	})
	if errors.Is(err, errGatewayLifecycle) {
		err = errors.Join(ErrGatewayReleaseIneligible, err)
	}
	return intent, changes, origins, err
}

func gatewayReleaseRoutes(raw []byte) (map[string]gatewayRoute, error) {
	var routes []gatewayRoute
	if err := json.Unmarshal(raw, &routes); err != nil || routes == nil || len(routes) > 24 {
		return nil, ErrGatewayReleaseIneligible
	}
	result := make(map[string]gatewayRoute, len(routes))
	for _, route := range routes {
		host := route.host()
		if _, duplicate := result[host]; duplicate || !validDomain(host) {
			return nil, ErrGatewayReleaseIneligible
		}
		result[host] = route
	}
	return result, nil
}

func gatewayReleaseChanges(current, candidate []byte, adopting bool) ([]GatewayReleaseChange, error) {
	before, err := gatewayReleaseRoutes(current)
	if err != nil {
		return nil, err
	}
	after, err := gatewayReleaseRoutes(candidate)
	if err != nil {
		return nil, err
	}
	for domain := range before {
		if _, ok := after[domain]; !ok {
			return nil, ErrGatewayReleaseIneligible
		}
	}
	changes := make([]GatewayReleaseChange, 0, len(after))
	for domain, next := range after {
		previous, exists := before[domain]
		if exists && reflect.DeepEqual(previous, next) {
			continue
		}
		if adopting {
			previous.ID = next.ID
			if !exists || !reflect.DeepEqual(previous, next) {
				return nil, ErrGatewayReleaseIneligible
			}
			changes = append(changes, GatewayReleaseChange{Domain: domain, Action: "adopt"})
			continue
		}
		diff, err := describeGatewayRouteDiff(previous, next, exists)
		if err != nil {
			return nil, err
		}
		action := "add"
		if exists {
			action = "update"
		}
		changes = append(changes, GatewayReleaseChange{Domain: domain, Action: action, Diff: &diff})
	}
	slices.SortFunc(changes, func(a, b GatewayReleaseChange) int {
		return cmp.Compare(a.Domain, b.Domain)
	})
	if !ValidGatewayReleaseChanges(changes) {
		return nil, ErrGatewayReleaseIneligible
	}
	return changes, nil
}
