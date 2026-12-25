package main

import (
	"reflect"
	"testing"
)

func TestFrontTabsAsksOnlyWhenAllowed(t *testing.T) {
	ts := []termSession{
		{id: "a", app: "/System/Applications/Utilities/Terminal.app", tty: "/dev/ttys003"},
		{id: "b", app: "/System/Applications/Utilities/Terminal.app", tty: "/dev/ttys004"},
		{id: "c", app: "/Applications/iTerm.app", tty: "/dev/ttys003"},
		{id: "d", app: "/Applications/Visual Studio Code.app", tty: "/dev/ttys003"},
	}
	var mayAsked, scripts []string
	run := func(front string, allowed bool, tty string) []string {
		mayAsked, scripts = nil, nil
		return frontTabsWith(ts,
			func() string { return front },
			func(id string) bool { mayAsked = append(mayAsked, id); return allowed },
			func(script string) string { scripts = append(scripts, script); return tty })
	}

	if got := run("com.apple.Terminal", true, "/dev/ttys003"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("Terminal in front: %v, want [a]", got)
	}
	if got := run("com.googlecode.iterm2", true, "/dev/ttys003"); !reflect.DeepEqual(got, []string{"c"}) {
		t.Errorf("iTerm2 in front: %v, want [c]", got)
	}
	if got := run("com.apple.Terminal", false, "/dev/ttys003"); got != nil || len(scripts) != 0 {
		t.Errorf("not allowed to ask: %v, scripts %q", got, scripts)
	}
	if got := run("com.microsoft.VSCode", true, "/dev/ttys003"); got != nil || len(mayAsked) != 0 || len(scripts) != 0 {
		t.Errorf("no terminal in front: %v, checked %v, scripts %q", got, mayAsked, scripts)
	}
	if got := run("com.apple.Terminal", true, ""); got != nil {
		t.Errorf("no tab: %v", got)
	}
}

// The permission check must never put up the prompt: for an app that is not
// running it just says no.
func TestMayAutomateAnAppThatIsNotRunning(t *testing.T) {
	if mayAutomate("com.example.vibe-semaphore.not-running") {
		t.Error("mayAutomate said yes for an app that is not running")
	}
}
