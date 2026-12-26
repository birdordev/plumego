package router

import (
	"net/url"
	"strings"
)

// Capture only the winning branch as recursion unwinds. Common routes
// need no heap scratch or shared pool. Deeper routes allocate once.
type captures []string

func (c *captures) set(index, count int, value string) {
	// The last parameter is captured first, before any value needs copying.
	if index >= len(*c) {
		*c = make(captures, count)
	}
	(*c)[index] = value
}

// matchNode finds the most specific complete match and copies its parameters
// out of local scratch storage before returning.
func matchNode(root *node, path string, escaped bool) *matchResult {
	if root == nil {
		return nil
	}

	var inline [8]string
	params := captures(inline[:])
	matched := matchBranch(root, path, 0, &params, escaped)
	if matched == nil {
		return nil
	}

	return newMatchResult(matched, matched.fullPath, params[:len(matched.paramKeys)])
}

func newMatchResult(matched *node, pattern string, params []string) *matchResult {
	result := &matchResult{
		Handler: matched.handler, RoutePattern: pattern, RouteName: matched.routeName, paramKeys: matched.paramKeys,
	}
	result.routeState.SetPattern(pattern)
	result.routeState.SetName(matched.routeName)
	for i, value := range params {
		result.routeState.AddParam(matched.paramKeys[i], value)
	}
	return result
}

// matchBranch tries static, parameter, and wildcard children in that order.
// A failed branch leaves params unchanged. A nil params pointer checks only
// for a match. Split the raw suffix lazily so a miss or wildcard never has
// to materialize the remaining segments. Decode only after splitting.
func matchBranch(current *node, path string, index int, params *captures, escaped bool) *node {
	// A single literal child has no fallback. Walk such chains without
	// recursive calls or scanning for separators ahead of a known literal.
	for path != "" && !escaped && len(current.children) == 1 {
		child := current.children[0]
		if child.paramName != "" {
			break
		}
		rest, ok := strings.CutPrefix(path, child.path)
		if !ok || (rest != "" && rest[0] != '/') {
			return nil
		}
		if rest != "" {
			rest = rest[1:]
		}
		current, path = child, rest
	}
	if path == "" {
		if current.handler != nil {
			return current
		}
		return nil
	}
	segment, rest, _ := strings.Cut(path, "/")
	if segment == "" {
		return nil
	}

	if escaped {
		segment, _ = url.PathUnescape(segment)
	}

	if child := findStaticChild(current, segment); child != nil && child.paramName == "" {
		if matched := matchBranch(child, rest, index, params, escaped); matched != nil {
			return matched
		}
	}
	if child := findParamChild(current); child != nil {
		if matched := matchBranch(child, rest, index+1, params, escaped); matched != nil {
			if params != nil {
				params.set(index, len(matched.paramKeys), segment)
			}
			return matched
		}
	}
	return matchWildcardTail(current, path, index, params, escaped)
}

func matchWildcardTail(current *node, path string, index int, params *captures, escaped bool) *node {
	if child := findWildChild(current); child != nil && child.handler != nil {
		if params != nil {
			tail := path
			if escaped {
				tail, _ = url.PathUnescape(tail)
			}
			params.set(index, len(child.paramKeys), tail)
		}
		return child
	}
	return nil
}
