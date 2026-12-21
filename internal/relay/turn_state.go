package relay

import (
	"container/list"
	"crypto/sha256"
	"net/http"
	"strings"
	"sync"

	"zss.local/zai/internal/manager"
)

const maxTurnStates = 512

func (s *worker) turnStateHeader() string {
	// The linked proxy shares one admission token between clients. Only
	// attachments to the HTTPS relay have a private session per launch.
	if provider, ok := s.provider.(interface{ RelayTurnStateHeader() string }); ok && s.proxy == nil {
		return provider.RelayTurnStateHeader()
	}
	return ""
}

func turnValue(headers http.Header, name string) string {
	if name == "" {
		return ""
	}
	values := headers.Values(name)
	if len(values) != 1 || len(values[0]) > 8192 {
		return ""
	}
	value := strings.Trim(values[0], " \t")
	for i := range len(value) {
		if value[i] < ' ' || value[i] > '~' {
			return ""
		}
	}
	return value
}

type turnRoute struct {
	profile, installation, workspace, origin, override string
	proxyID                                            string
	proxyRevision                                      int64
	directFallback                                     bool
}

func routeForTurn(grant manager.RelayGrant) turnRoute {
	proxyID, revision := grant.OutboundProxyIdentity()
	return turnRoute{
		profile: grant.ProfileID, installation: grant.InstallationID,
		workspace: grant.WorkspaceID, origin: grant.Origin, override: grant.Override,
		proxyID: proxyID, proxyRevision: revision, directFallback: grant.OutboundProxyFallback(),
	}
}

// Keep only digests of server-issued tokens for this attachment. Never
// retain a full grant, which contains the issuing profile's access token.
type turnStates struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]*list.Element
	recent  list.List
}

type turnEntry struct {
	digest [sha256.Size]byte
	route  turnRoute
}

func (s *turnStates) remember(value string, route turnRoute) {
	digest := sha256.Sum256([]byte(value))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[[sha256.Size]byte]*list.Element)
	}
	if existing := s.entries[digest]; existing != nil {
		s.recent.Remove(existing)
	}
	s.entries[digest] = s.recent.PushFront(turnEntry{digest, route})
	if s.recent.Len() > maxTurnStates {
		oldest := s.recent.Remove(s.recent.Back()).(turnEntry)
		delete(s.entries, oldest.digest)
	}
}

func (s *turnStates) lookup(value string, route turnRoute) string {
	if value == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(value))
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.entries[digest]; entry != nil && entry.Value.(turnEntry).route == route {
		s.recent.MoveToFront(entry)
		return value
	}
	return ""
}
