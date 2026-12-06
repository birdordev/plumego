package redfish

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

type inventoryResource struct {
	link
	Type string `json:"@odata.type"`
}

type inventoryCollection struct {
	inventoryResource
	collection
}

func (c *Client) inventoryMembers(ctx context.Context, root *url.URL, kind string, maxCount int) ([]*url.URL, error) {
	target := root
	base := strings.TrimSuffix(root.Path, "/")
	pages := make(map[string]bool)
	seen := make(map[string]bool)
	var members []*url.URL
	total := -1
	for range maxCollectionPages {
		if pages[target.RawQuery] {
			return nil, invalidResponse()
		}
		pages[target.RawQuery] = true
		var list inventoryCollection
		if err := c.get(ctx, target, &list); err != nil {
			return nil, err
		}
		if !c.inventoryResourceMatches(list.inventoryResource, target, kind) ||
			list.Members == nil || list.Count == nil || *list.Count < 0 || *list.Count > maxCount ||
			(total >= 0 && total != *list.Count) || len(members)+len(list.Members) > *list.Count {
			return nil, invalidResponse()
		}
		total = *list.Count
		for _, member := range list.Members {
			path, err := c.sameOriginLink(member.ID)
			if err != nil || path.RawQuery != "" || !inventoryChild(path.Path, base) {
				return nil, invalidResponse()
			}
			id := strings.TrimSuffix(path.Path, "/")
			if seen[id] {
				return nil, invalidResponse()
			}
			seen[id] = true
			members = append(members, path)
		}
		if list.Next == "" {
			if len(members) != total {
				return nil, invalidResponse()
			}
			return members, nil
		}
		next, err := c.nextCollectionPage(list.Next, base)
		if err != nil {
			return nil, err
		}
		target = next
	}
	return nil, invalidResponse()
}

func (c *Client) inventoryResourceMatches(resource inventoryResource, target *url.URL, kind string) bool {
	ref, err := c.sameOriginLink(resource.ID)
	return err == nil && (ref.RawQuery == "" || ref.RawQuery == target.RawQuery) &&
		strings.TrimSuffix(ref.Path, "/") == strings.TrimSuffix(target.Path, "/") &&
		strings.HasPrefix(resource.Type, "#"+kind+".") && strings.HasSuffix(resource.Type, "."+kind)
}

func inventoryChild(path, parent string) bool {
	child, ok := strings.CutPrefix(strings.TrimSuffix(path, "/"), parent+"/")
	return ok && child != "" && !strings.Contains(child, "/")
}

func (c *Client) inventoryChildResource(parent *url.URL, advertised json.RawMessage, child string) (*url.URL, error) {
	if len(advertised) == 0 || string(advertised) == "null" {
		return nil, nil
	}
	var ref link
	if json.Unmarshal(advertised, &ref) != nil {
		return nil, invalidResponse()
	}
	path, err := c.sameOriginLink(ref.ID)
	if err != nil || path.RawQuery != "" || strings.TrimSuffix(path.Path, "/") != strings.TrimSuffix(parent.Path, "/")+"/"+child {
		return nil, invalidResponse()
	}
	return path, nil
}

func (c *Client) linkedSystemChassis(raw json.RawMessage) (map[string]*url.URL, error) {
	var chassis []link
	if len(raw) != 0 && json.Unmarshal(raw, &chassis) != nil {
		return nil, invalidResponse()
	}
	parents := make(map[string]*url.URL, len(chassis))
	for _, ref := range chassis {
		path, err := c.sameOriginLink(ref.ID)
		if err != nil || path.RawQuery != "" || !inventoryChild(path.Path, rootPath+"Chassis") {
			return nil, invalidResponse()
		}
		parents[strings.TrimSuffix(path.Path, "/")] = path
	}
	return parents, nil
}
