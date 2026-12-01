package antigravitysession

import "testing"

func TestWithAbsentTerminalUsesStoredProfilesAndCurrentVisibility(t *testing.T) {
	history, err := openHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = history.db.Close() })
	_, err = history.db.Exec(`INSERT INTO conversations
		(id,native_id,cwd,profile,row_json,generation,revision,ordinal,uncertain,hidden)
		VALUES ('other-profile','fixture','/fixture','/other','{}','gen',1,0,0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{ctx: t.Context(), store: history, rows: map[string]*conversation{
		"visible-offline": {uncertain: true},
		"hidden":          {hidden: true},
		"resuming":        {hidden: true, busy: true},
		"stopping":        {hidden: true, stopping: true},
	}}
	for _, tc := range []struct {
		id     string
		absent bool
	}{
		{id: "other-profile"},
		{id: "visible-offline"},
		{id: "hidden", absent: true},
		{id: "resuming"},
		{id: "stopping"},
		{id: "unlisted", absent: true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			called := false
			if err := h.WithAbsentTerminal(t.Context(), tc.id, func() error {
				called = true
				return nil
			}); err != nil || called != tc.absent {
				t.Fatalf("recorded absence=%v, want %v, err=%v", called, tc.absent, err)
			}
		})
	}
}
