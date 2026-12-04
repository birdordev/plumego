package redfish

import (
	"context"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

type EventSubscriptions struct {
	client     *Client
	collection *url.URL
	enabled    bool
}

type eventSubscriptionDocument struct {
	link
	Destination string `json:"Destination"`
	Context     string `json:"Context"`
	Protocol    string `json:"Protocol"`
	EventFormat string `json:"EventFormatType"`
	Type        string `json:"SubscriptionType"`
	VerifyPeer  *bool  `json:"VerifyCertificate"`
}

func (c *Client) EventSubscriptions(ctx context.Context) (EventSubscriptions, error) {
	if c.eventService == "" {
		return EventSubscriptions{}, &provider.Failure{Kind: provider.Unsupported}
	}
	service, err := c.sameOriginLink(c.eventService)
	if err != nil || service.RawQuery != "" {
		return EventSubscriptions{}, invalidResponse()
	}
	var doc struct {
		link
		Enabled       *bool `json:"ServiceEnabled"`
		Subscriptions link  `json:"Subscriptions"`
	}
	if err := c.get(ctx, service, &doc); err != nil {
		return EventSubscriptions{}, err
	}
	if !c.matchesResource(doc.ID, service) {
		return EventSubscriptions{}, invalidResponse()
	}
	collection, err := c.sameOriginLink(doc.Subscriptions.ID)
	if err != nil || collection.RawQuery != "" ||
		strings.TrimSuffix(collection.Path, "/") != strings.TrimSuffix(service.Path, "/")+"/Subscriptions" {
		return EventSubscriptions{}, invalidResponse()
	}
	return EventSubscriptions{client: c, collection: collection, enabled: doc.Enabled == nil || *doc.Enabled}, nil
}

// Find 完整读取订阅清单，单个匹配才能用于恢复之前登记的创建请求。
func (s EventSubscriptions) Find(ctx context.Context, destination string) (string, error) {
	var match string
	page := s.collection
	seenPages := make(map[string]bool)
	seenMembers := make(map[string]bool)
	expected := -1
	for {
		if len(seenPages) >= maxCollectionPages || seenPages[page.RawQuery] {
			return "", invalidResponse()
		}
		seenPages[page.RawQuery] = true
		var list collection
		if err := s.client.get(ctx, page, &list); err != nil {
			return "", err
		}
		if list.Count == nil || *list.Count < 0 || *list.Count > provider.MaxPageObjects || list.Members == nil ||
			(expected >= 0 && expected != *list.Count) || len(seenMembers)+len(list.Members) > *list.Count {
			return "", invalidResponse()
		}
		expected = *list.Count
		for _, entry := range list.Members {
			member, err := s.member(entry.ID)
			if err != nil || seenMembers[member.Path] {
				return "", invalidResponse()
			}
			seenMembers[member.Path] = true
			doc, _, err := s.read(ctx, member)
			if err != nil {
				return "", err
			}
			if doc.Context == s.client.Identity() && doc.Destination == destination {
				if match != "" || !doc.matches(s.client.Identity(), destination) {
					return "", &provider.Failure{Kind: provider.PreconditionFailed}
				}
				match = member.Path
			}
		}
		if list.Next == "" {
			if len(seenMembers) != expected {
				return "", invalidResponse()
			}
			return match, nil
		}
		next, err := s.client.nextCollectionPage(list.Next, strings.TrimSuffix(s.collection.Path, "/"))
		if err != nil {
			return "", err
		}
		page = next
	}
}

func (s EventSubscriptions) member(value string) (*url.URL, error) {
	member, err := s.client.sameOriginLink(value)
	if err != nil || member.RawQuery != "" {
		return nil, invalidResponse()
	}
	member.Path = strings.TrimSuffix(member.Path, "/")
	id, child := strings.CutPrefix(member.Path, strings.TrimSuffix(s.collection.Path, "/")+"/")
	if !child || id == "" || strings.Contains(id, "/") {
		return nil, invalidResponse()
	}
	return member, nil
}

func (s EventSubscriptions) read(ctx context.Context, member *url.URL) (eventSubscriptionDocument, string, error) {
	var doc eventSubscriptionDocument
	etag, err := s.client.readDocument(ctx, member, &doc, true)
	if err == nil && !s.client.matchesResource(doc.ID, member) {
		err = invalidResponse()
	}
	return doc, etag, err
}

func (c *Client) matchesResource(value string, expected *url.URL) bool {
	resource, err := c.sameOriginLink(value)
	return err == nil && resource.RawQuery == "" && strings.TrimSuffix(resource.Path, "/") == strings.TrimSuffix(expected.Path, "/")
}

func (d eventSubscriptionDocument) matches(identity, destination string) bool {
	return d.Context == identity && d.Destination == destination && d.Protocol == "Redfish" &&
		(d.EventFormat == "" || d.EventFormat == "Event") && (d.Type == "" || d.Type == "RedfishEvent") &&
		d.VerifyPeer != nil && *d.VerifyPeer
}

func (s EventSubscriptions) Confirm(ctx context.Context, path, destination string) (bool, error) {
	member, err := s.member(path)
	if err != nil {
		return false, err
	}
	doc, _, err := s.read(ctx, member)
	if provider.IsFailure(err, provider.Absent) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !doc.matches(s.client.Identity(), destination) {
		return false, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return true, nil
}
