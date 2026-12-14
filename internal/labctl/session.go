package labctl

import (
	"fmt"
	"strings"
	"time"
)

// Session models one item from `labctl playground list -o json`.
type Session struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	CreatedAt   string        `json:"createdAt"`
	ExpiresInMS int64         `json:"expiresIn"`
	MaxPlayTime string        `json:"maxPlayTime"`
	PageURL     string        `json:"pageUrl"`
	Status      SessionStatus `json:"status"`
	Playground  PlaygroundRef `json:"playground"`
	Machines    []MachineSpec `json:"machines"`
}

type SessionStatus struct {
	StateEvents []StateEvent    `json:"stateEvents"`
	Machines    []MachineStatus `json:"machines"`
}

type StateEvent struct {
	State string `json:"state"`
	At    string `json:"at"`
}

type MachineStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type PlaygroundRef struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

type MachineSpec struct {
	Name string `json:"name"`
}

func isActiveState(state string) bool {
	switch state {
	case "CREATED", "WARMING_UP", "WARMED_UP", "STARTING", "INITIALIZING", "RUNNING":
		return true
	default:
		return false
	}
}

func isTerminalState(state string) bool {
	switch state {
	case "STOPPED", "TERMINATED", "DESTROYED", "DELETED":
		return true
	default:
		return false
	}
}

func (s Session) latestEventState() string {
	if n := len(s.Status.StateEvents); n > 0 {
		return strings.ToUpper(strings.TrimSpace(s.Status.StateEvents[n-1].State))
	}
	return ""
}

// State returns the authoritative lifecycle state for the session.
// When session-level state events are absent or blank, any active machine state
// takes precedence over non-terminal states, which in turn take precedence over
// terminal states.
func (s Session) State() string {
	if ev := s.latestEventState(); ev != "" {
		return ev
	}
	firstNonTerminal := ""
	firstTerminal := ""
	for _, m := range s.Status.Machines {
		st := strings.ToUpper(strings.TrimSpace(m.State))
		if st == "" {
			st = "UNKNOWN"
		}
		if isActiveState(st) {
			return st
		}
		if !isTerminalState(st) && firstNonTerminal == "" {
			firstNonTerminal = st
		}
		if isTerminalState(st) && firstTerminal == "" {
			firstTerminal = st
		}
	}
	if firstNonTerminal != "" {
		return firstNonTerminal
	}
	if firstTerminal != "" {
		return firstTerminal
	}
	return "UNKNOWN"
}

// IsActive reports whether the session occupies an active playground slot.
func (s Session) IsActive() bool {
	return isActiveState(s.State())
}

// IsTerminal reports whether the session is in a known terminal state.
// When session-level state events are absent or blank, every reported machine
// must be in a known terminal state.
func (s Session) IsTerminal() bool {
	if ev := s.latestEventState(); ev != "" {
		return isTerminalState(ev)
	}
	if len(s.Status.Machines) == 0 {
		return false
	}
	for _, m := range s.Status.Machines {
		if !isTerminalState(strings.ToUpper(strings.TrimSpace(m.State))) {
			return false
		}
	}
	return true
}

// DisplayName returns the session title when set, otherwise its playground slug + short ID.
func (s Session) DisplayName() string {
	if strings.TrimSpace(s.Title) != "" {
		return s.Title
	}
	short := s.ID
	if len(short) > 8 {
		short = short[:8]
	}
	if s.Playground.Name != "" {
		return fmt.Sprintf("%s (%s)", s.Playground.Name, short)
	}
	return short
}

// ExpiresInDuration formats the remaining lifetime in human-readable form.
func (s Session) ExpiresInDuration() string {
	if s.ExpiresInMS <= 0 {
		return "-"
	}
	d := (time.Duration(s.ExpiresInMS) * time.Millisecond).Truncate(time.Minute)
	if d < time.Minute {
		return "<1m"
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}

// IsProtected reports whether the session title begins with any configured
// protected prefix (case-insensitive).
func (s Session) IsProtected(prefixes []string) (bool, string) {
	title := strings.ToLower(strings.TrimSpace(s.Title))
	if title == "" {
		return false, ""
	}
	for _, p := range prefixes {
		clean := strings.ToLower(strings.TrimSpace(p))
		if clean != "" && strings.HasPrefix(title, clean) {
			return true, p
		}
	}
	return false, ""
}

// ActiveSessions filters sessions to those in known active states.
func ActiveSessions(sessions []Session) []Session {
	var active []Session
	for _, s := range sessions {
		if s.IsActive() {
			active = append(active, s)
		}
	}
	return active
}

// NonTerminalSessions filters sessions to those that have not reached a known
// terminal state (used fail-closed for slot capacity and destroy target lookup).
func NonTerminalSessions(sessions []Session) []Session {
	var live []Session
	for _, s := range sessions {
		if !s.IsTerminal() {
			live = append(live, s)
		}
	}
	return live
}

// CheckCapacity verifies that launching another playground will not exceed maxSlots.
// It counts every non-terminal session fail-closed so transitional or new states
// (e.g. STOPPING, PAUSED) cannot bypass the cap. A maxSlots value <= 0 disables the check.
func CheckCapacity(sessions []Session, maxSlots int) error {
	if maxSlots <= 0 {
		return nil
	}
	occupied := NonTerminalSessions(sessions)
	if len(occupied) < maxSlots {
		return nil
	}
	names := make([]string, 0, len(occupied))
	for _, s := range occupied {
		names = append(names, s.DisplayName())
	}
	return fmt.Errorf("playground slot limit reached (%d/%d active: %s); destroy a session or wait for a slot", len(occupied), maxSlots, strings.Join(names, ", "))
}

// ResolveDestroyTarget resolves a non-terminal session for destructive operations
// using strict matching only: exact ID, exact title, exact "lab-"+query title,
// or a unique hex ID prefix of at least 8 characters (matching `labrig ls`).
// Title prefix fallback is intentionally disallowed so a stale or expired name
// (e.g. `down cluster`) can never redirect destruction to an unrelated session
// such as `lab-cluster-prod`.
func ResolveDestroyTarget(sessions []Session, query string) (Session, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return Session{}, fmt.Errorf("session name or ID is required")
	}

	live := NonTerminalSessions(sessions)
	if s, matched, err := resolveExactSession(live, q); matched || err != nil {
		return s, err
	}

	if len(q) >= 8 && isHexString(q) {
		ql := strings.ToLower(q)
		var idMatches []Session
		for _, s := range live {
			if strings.HasPrefix(strings.ToLower(s.ID), ql) {
				idMatches = append(idMatches, s)
			}
		}
		if len(idMatches) == 1 {
			return idMatches[0], nil
		}
		if len(idMatches) > 1 {
			names := make([]string, 0, len(idMatches))
			for _, s := range idMatches {
				names = append(names, fmt.Sprintf("%s [%s]", s.DisplayName(), shortID(s.ID)))
			}
			return Session{}, fmt.Errorf("ambiguous ID prefix %q (%s); pass a longer ID", q, strings.Join(names, ", "))
		}
	}

	return Session{}, fmt.Errorf("no active playground matching %q (pass the exact name, full ID, or 8+ char ID prefix from 'labrig ls')", q)
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

func resolveExactSession(sessions []Session, q string) (Session, bool, error) {
	ql := strings.ToLower(q)
	labPrefixed := "lab-" + ql

	for _, s := range sessions {
		if strings.EqualFold(s.ID, q) {
			return s, true, nil
		}
	}
	var exactTitle []Session
	for _, s := range sessions {
		if strings.EqualFold(strings.TrimSpace(s.Title), q) {
			exactTitle = append(exactTitle, s)
		}
	}
	if len(exactTitle) == 1 {
		return exactTitle[0], true, nil
	}
	if len(exactTitle) > 1 {
		return Session{}, true, fmt.Errorf("ambiguous title %q matches %d sessions; use the playground ID", q, len(exactTitle))
	}
	var exactPrefixed []Session
	for _, s := range sessions {
		if strings.EqualFold(strings.TrimSpace(s.Title), labPrefixed) {
			exactPrefixed = append(exactPrefixed, s)
		}
	}
	if len(exactPrefixed) == 1 {
		return exactPrefixed[0], true, nil
	}
	if len(exactPrefixed) > 1 {
		return Session{}, true, fmt.Errorf("ambiguous name %q matches %d sessions; use the playground ID", q, len(exactPrefixed))
	}
	return Session{}, false, nil
}

// ResolveSession selects one session matching query by exact ID, exact Title,
// exact "lab-"+query title, unique ID prefix, or unique Title prefix.
// When query is empty and allowImplicitSingle is true, a single active unprotected
// session is selected automatically.
func ResolveSession(sessions []Session, query string, protectedPrefixes []string, allowImplicitSingle bool) (Session, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		if !allowImplicitSingle {
			return Session{}, fmt.Errorf("session name or ID is required")
		}
		var candidates []Session
		for _, s := range ActiveSessions(sessions) {
			if ok, _ := s.IsProtected(protectedPrefixes); !ok {
				candidates = append(candidates, s)
			}
		}
		if len(candidates) == 0 {
			return Session{}, fmt.Errorf("no active unprotected playground found; pass an explicit name or ID")
		}
		if len(candidates) == 1 {
			return candidates[0], nil
		}
		names := make([]string, 0, len(candidates))
		for _, s := range candidates {
			names = append(names, s.DisplayName())
		}
		return Session{}, fmt.Errorf("multiple active playgrounds (%s); specify a name or ID", strings.Join(names, ", "))
	}

	ql := strings.ToLower(q)
	labPrefixed := "lab-" + ql

	// 1. Exact ID match
	for _, s := range sessions {
		if strings.EqualFold(s.ID, q) {
			return s, nil
		}
	}
	// 2. Exact title match
	var exactTitle []Session
	for _, s := range sessions {
		if strings.EqualFold(strings.TrimSpace(s.Title), q) {
			exactTitle = append(exactTitle, s)
		}
	}
	if len(exactTitle) == 1 {
		return exactTitle[0], nil
	}
	if len(exactTitle) > 1 {
		return Session{}, fmt.Errorf("ambiguous title %q matches %d sessions; use the playground ID", q, len(exactTitle))
	}
	// 3. Exact "lab-<query>" title match
	var exactPrefixed []Session
	for _, s := range sessions {
		if strings.EqualFold(strings.TrimSpace(s.Title), labPrefixed) {
			exactPrefixed = append(exactPrefixed, s)
		}
	}
	if len(exactPrefixed) == 1 {
		return exactPrefixed[0], nil
	}
	if len(exactPrefixed) > 1 {
		return Session{}, fmt.Errorf("ambiguous name %q matches %d sessions; use the playground ID", q, len(exactPrefixed))
	}

	// 4. Unique ID prefix or Title prefix (including playground name when untitled)
	var prefixMatches []Session
	for _, s := range sessions {
		idLower := strings.ToLower(s.ID)
		titleLower := strings.ToLower(strings.TrimSpace(s.Title))
		pgLower := strings.ToLower(strings.TrimSpace(s.Playground.Name))
		if strings.HasPrefix(idLower, ql) ||
			(titleLower != "" && (strings.HasPrefix(titleLower, ql) || strings.HasPrefix(titleLower, labPrefixed))) ||
			(titleLower == "" && strings.HasPrefix(pgLower, ql)) {
			prefixMatches = append(prefixMatches, s)
		}
	}
	if len(prefixMatches) == 1 {
		return prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		names := make([]string, 0, len(prefixMatches))
		for _, s := range prefixMatches {
			names = append(names, fmt.Sprintf("%s [%s]", s.DisplayName(), shortID(s.ID)))
		}
		return Session{}, fmt.Errorf("ambiguous match %q (%s); pass a more specific name or ID", q, strings.Join(names, ", "))
	}

	return Session{}, fmt.Errorf("no playground matching %q (run 'labrig ls' to see active sessions)", q)
}

// ParseCSV splits a comma-separated environment or flag value.
func ParseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
