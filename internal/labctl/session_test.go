package labctl

import (
	"strings"
	"testing"
)

func TestParseSessionsJSON(t *testing.T) {
	// Representative live payload from `labctl playground list -o json`.
	raw := `[
	  {
	    "id": "6b1ee82ebc65df05024972d4",
	    "title": "",
	    "expiresIn": 18295363,
	    "status": {
	      "stateEvents": [
	        {"state": "CREATED", "at": "2026-12-13T18:39:11Z"},
	        {"state": "RUNNING", "at": "2026-12-13T18:47:10Z"}
	      ],
	      "machines": [{"name": "ubuntu-01", "state": "RUNNING"}]
	    },
	    "playground": {"name": "ubuntu-26-04", "title": "Ubuntu 26.04"},
	    "pageUrl": "https://labs.iximiuz.com/playgrounds/ubuntu-26-04/6b1ee82ebc65df05024972d4"
	  }
	]`
	sessions, err := ParseSessionsJSON(raw)
	if err != nil {
		t.Fatalf("ParseSessionsJSON error: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	s := sessions[0]
	if s.State() != "RUNNING" || !s.IsActive() {
		t.Errorf("State=%q IsActive=%v, want RUNNING/true", s.State(), s.IsActive())
	}
	if s.Playground.Name != "ubuntu-26-04" {
		t.Errorf("Playground.Name = %q, want ubuntu-26-04", s.Playground.Name)
	}
	if got := s.ExpiresInDuration(); got != "5h4m" {
		t.Errorf("ExpiresInDuration() = %q, want 5h4m", got)
	}

	empty, err := ParseSessionsJSON("null")
	if err != nil || len(empty) != 0 {
		t.Errorf("ParseSessionsJSON(null) = (%v, %v), want empty/nil", empty, err)
	}
	emptyArr, err := ParseSessionsJSON("[]")
	if err != nil || len(emptyArr) != 0 {
		t.Errorf("ParseSessionsJSON([]) = (%v, %v), want empty/nil", emptyArr, err)
	}
	for _, bad := range []string{
		"",
		"   \n",
		"[{}]",
		"[null]",
		`[{"id":"   "}]`,
		`[{"status":{"machines":[{"name":"m1","state":"RUNNING"}]}}]`,
	} {
		if _, err := ParseSessionsJSON(bad); err == nil {
			t.Errorf("ParseSessionsJSON(%q) = nil error, want error", bad)
		}
	}
}

func TestMixedMachineStatesWithoutStateEvents(t *testing.T) {
	mk := func(states ...string) Session {
		machines := make([]MachineStatus, 0, len(states))
		for i, st := range states {
			machines = append(machines, MachineStatus{Name: "m" + string(rune('1'+i)), State: st})
		}
		return Session{ID: "mixed", Status: SessionStatus{Machines: machines}}
	}

	// Both orderings of STOPPED + RUNNING must report active and non-terminal.
	for _, s := range []Session{mk("STOPPED", "RUNNING"), mk("RUNNING", "STOPPED")} {
		if !s.IsActive() {
			t.Errorf("mixed machines %+v: IsActive=false, want true", s.Status.Machines)
		}
		if s.IsTerminal() {
			t.Errorf("mixed machines %+v: IsTerminal=true, want false", s.Status.Machines)
		}
		if s.State() != "RUNNING" {
			t.Errorf("mixed machines %+v: State=%q, want RUNNING", s.Status.Machines, s.State())
		}
	}

	// STOPPED + STOPPING is neither active nor terminal.
	stopping := mk("STOPPED", "STOPPING")
	if stopping.IsActive() || stopping.IsTerminal() || stopping.State() != "STOPPING" {
		t.Errorf("STOPPED+STOPPING: active=%v terminal=%v state=%q", stopping.IsActive(), stopping.IsTerminal(), stopping.State())
	}

	// All machines STOPPED is terminal and not active.
	allStopped := mk("STOPPED", "TERMINATED")
	if allStopped.IsActive() || !allStopped.IsTerminal() {
		t.Errorf("all terminal: active=%v terminal=%v", allStopped.IsActive(), allStopped.IsTerminal())
	}

	// Blank final stateEvent must fall back consistently to machine state in State, IsActive, and CheckCapacity.
	blankEventRunning := Session{
		ID:    "blank-ev",
		Title: "lab-blank",
		Status: SessionStatus{
			StateEvents: []StateEvent{{State: ""}},
			Machines:    []MachineStatus{{Name: "m1", State: "RUNNING"}},
		},
	}
	if blankEventRunning.State() != "RUNNING" || !blankEventRunning.IsActive() || blankEventRunning.IsTerminal() {
		t.Errorf("blank event + RUNNING machine: state=%q active=%v terminal=%v",
			blankEventRunning.State(), blankEventRunning.IsActive(), blankEventRunning.IsTerminal())
	}
	if err := CheckCapacity([]Session{blankEventRunning}, 1); err == nil {
		t.Error("CheckCapacity missed active machine hidden behind blank stateEvent")
	}
}

func TestCapacityAndProtectedGuards(t *testing.T) {
	mk := func(id, title, state string) Session {
		return Session{
			ID:         id,
			Title:      title,
			Playground: PlaygroundRef{Name: "ubuntu-26-04"},
			Status:     SessionStatus{StateEvents: []StateEvent{{State: state}}},
		}
	}
	sessions := []Session{
		mk("aaa111", "ci-repo-1234", "RUNNING"),
		mk("bbb222", "lab-dev", "STARTING"),
		mk("ccc333", "old-stopped", "STOPPED"),
	}

	// Only 2 non-terminal sessions (STOPPED does not occupy a slot).
	if err := CheckCapacity(sessions, 3); err != nil {
		t.Errorf("CheckCapacity(2 active, max 3) unexpected error: %v", err)
	}
	if err := CheckCapacity(sessions, 2); err == nil || !strings.Contains(err.Error(), "2/2") {
		t.Errorf("CheckCapacity(2 active, max 2) = %v, want slot limit error", err)
	}
	if err := CheckCapacity(sessions, 0); err != nil {
		t.Errorf("CheckCapacity(max 0) unexpected error: %v", err)
	}

	// Non-terminal states such as STOPPING and PAUSED must also count toward the cap.
	transitional := []Session{
		mk("t1", "lab-run", "RUNNING"),
		mk("t2", "lab-stop", "STOPPING"),
		mk("t3", "lab-pause", "PAUSED"),
	}
	if err := CheckCapacity(transitional, 2); err == nil || !strings.Contains(err.Error(), "3/2") {
		t.Errorf("CheckCapacity(RUNNING+STOPPING+PAUSED, max 2) = %v, want 3/2 slot limit error", err)
	}

	if ok, match := sessions[0].IsProtected([]string{"CI-", "repro-"}); !ok || match != "CI-" {
		t.Errorf("IsProtected(ci-repo-1234) = (%v, %q), want (true, CI-)", ok, match)
	}
	if ok, _ := sessions[1].IsProtected([]string{"ci-", "repro-"}); ok {
		t.Error("IsProtected(lab-dev) = true, want false")
	}
}

func TestResolveSessionPriorityAndAmbiguity(t *testing.T) {
	mk := func(id, title, pg, state string) Session {
		return Session{
			ID:         id,
			Title:      title,
			Playground: PlaygroundRef{Name: pg},
			Status:     SessionStatus{StateEvents: []StateEvent{{State: state}}},
		}
	}
	sessions := []Session{
		mk("1111aaaa0000", "ci-runner-1", "docker", "RUNNING"),
		mk("2222bbbb0000", "lab-k3s", "k3s", "RUNNING"),
		mk("2222cccc0000", "lab-k3s-2", "k3s", "RUNNING"),
	}
	protected := []string{"ci-"}

	// Exact shorthand without "lab-" resolves lab-k3s cleanly despite lab-k3s-2 sharing prefix.
	got, err := ResolveSession(sessions, "k3s", protected, false)
	if err != nil || got.ID != "2222bbbb0000" {
		t.Fatalf("ResolveSession(k3s) = (%q, %v), want 2222bbbb0000", got.ID, err)
	}

	// Ambiguous ID prefix fails cleanly.
	if _, err := ResolveSession(sessions, "2222", protected, false); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ResolveSession(2222) = %v, want ambiguous error", err)
	}

	// Implicit empty query selects the single unprotected active session, ignoring protected ci-*.
	single := sessions[:2]
	got, err = ResolveSession(single, "", protected, true)
	if err != nil || got.ID != "2222bbbb0000" {
		t.Fatalf("ResolveSession('', implicit) = (%q, %v), want 2222bbbb0000", got.ID, err)
	}

	// Empty query with allowImplicitSingle=false (used by down) always requires explicit target.
	if _, err := ResolveSession(single, "", protected, false); err == nil {
		t.Error("ResolveSession('', explicit required) = nil error, want error")
	}
}
