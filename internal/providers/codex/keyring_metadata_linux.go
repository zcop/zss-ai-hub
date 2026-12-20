package codex

import (
	"context"
	"regexp"
	"strings"
)

const secretServiceObject = "/org/freedesktop/secrets"

type keyringItem struct {
	path, collection string
}

var (
	aliasReply     = regexp.MustCompile(`^\(objectpath '(/org/freedesktop/secrets/collection/[a-zA-Z0-9_]+)',\)$`)
	searchReply    = regexp.MustCompile(`^\((@ao \[\]|\[[^\[\]]*\]), (@ao \[\]|\[[^\[\]]*\])\)$`)
	itemReply      = regexp.MustCompile(`^(?:objectpath )?'(/org/freedesktop/secrets/collection/[a-zA-Z0-9_/]+)'$`)
	attributeReply = regexp.MustCompile(`^\(<\{([^{}]+)\}>,\)$`)
	attributePair  = regexp.MustCompile(`^'([a-z]+)': '([^'\\]+)'$`)
)

// secret-tool can choose an arbitrary match and can create a second match in
// the default collection. Verify uniqueness, collection and exact native
// attributes before giving secret-tool an identifier. These calls never
// request secret data.
func (s *linuxCredentialStore) findItem(ctx context.Context) (keyringItem, error) {
	var item keyringItem
	if err := s.verifyConfig(); err != nil {
		return item, err
	}
	defaultReply, err := s.metadata(ctx, secretServiceObject, "org.freedesktop.Secret.Service.ReadAlias", "default")
	if err != nil {
		return item, err
	}
	match := aliasReply.FindStringSubmatch(defaultReply)
	if len(match) == 0 {
		return item, errKeyringUnavailable
	}
	item.collection = match[1]
	selectors := "{'service': '" + keyringService + "', 'username': '" + s.account + "'}"
	search, err := s.metadata(ctx, secretServiceObject, "org.freedesktop.Secret.Service.SearchItems", selectors)
	if err != nil {
		return item, err
	}
	match = searchReply.FindStringSubmatch(search)
	if len(match) == 0 {
		return item, errKeyringConflict
	}
	for _, list := range match[1:] {
		if list == "@ao []" || list == "[]" {
			continue
		}
		for part := range strings.SplitSeq(strings.Trim(list, "[]"), ", ") {
			path := itemReply.FindStringSubmatch(part)
			if len(path) == 0 || item.path != "" || !strings.HasPrefix(path[1], item.collection+"/") {
				return item, errKeyringConflict
			}
			item.path = path[1]
		}
	}
	if item.path == "" {
		return item, nil
	}
	attrs, err := s.metadata(ctx, item.path, "org.freedesktop.DBus.Properties.Get", "org.freedesktop.Secret.Item", "Attributes")
	if err != nil {
		return item, err
	}
	if !s.matchAttributes(attrs) {
		return item, errKeyringConflict
	}
	return item, nil
}

func (s *linuxCredentialStore) matchAttributes(reply string) bool {
	match := attributeReply.FindStringSubmatch(reply)
	if len(match) == 0 {
		return false
	}
	expected := map[string]string{}
	attrs := s.attributes()
	for i := 0; i < len(attrs); i += 2 {
		expected[attrs[i]] = attrs[i+1]
	}
	for pair := range strings.SplitSeq(match[1], ", ") {
		item := attributePair.FindStringSubmatch(pair)
		if len(item) == 0 || expected[item[1]] != item[2] {
			return false
		}
		delete(expected, item[1])
	}
	return len(expected) == 0
}

func (s *linuxCredentialStore) metadata(ctx context.Context, path, method string, args ...string) (string, error) {
	options := []string{
		"call", "--session", "--dest", "org.freedesktop.secrets",
		"--object-path", path, "--method", method,
	}
	raw, err := s.run(ctx, s.dbusTool, nil, append(options, args...)...)
	return strings.TrimSpace(string(raw)), err
}
