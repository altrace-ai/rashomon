package store

import "testing"

// TestShield_ConfigSwitch: the shield key is off by default and on only where
// it is exactly "on", since on refuses a person's calls; UpdateConfig round
// trips it and keeps the others.
func TestShield_ConfigSwitch(t *testing.T) {
	for _, c := range []struct {
		value           string
		on, switchedOff bool
	}{{"", false, false}, {"on", true, false}, {"off", false, true}, {"On", false, true}, {"true", false, true}} {
		cfg := Config{Shield: c.value}
		if on, off := cfg.ShieldOn(), cfg.ShieldSwitchedOff(); on != c.on || off != c.switchedOff {
			t.Errorf("shield %q: on = %v, switched off = %v; want %v and %v", c.value, on, off, c.on, c.switchedOff)
		}
	}
	root := t.TempDir()
	if _, err := UpdateConfig(root, func(c *Config) { c.Shield = SwitchOn; c.EditMarks = SwitchOff }); err != nil {
		t.Fatal(err)
	}
	c, err := ReadConfig(root)
	if err != nil || !c.ShieldOn() || !c.EditMarksSwitchedOff() {
		t.Errorf("round trip: %+v, %v; want the shield on and the marks off", c, err)
	}
	if c.extra["shield"] != nil {
		t.Error("shield is named by Config and was also kept as an unknown key")
	}
}
