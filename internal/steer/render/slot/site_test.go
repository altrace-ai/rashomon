package slot

import (
	"errors"
	"testing"
)

func TestSlotSite_RefusesSecretShapedPathAndTraversal(t *testing.T) {
	ok := NewSite("api/login.go", 88)
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid Site refused: %v", err)
	}
	if ok.Text() != "'api/login.go:88'" {
		t.Errorf("Site.Text() = %q, want 'api/login.go:88'", ok.Text())
	}
	if unconfirmed := NewSite("api/login.go", 0); unconfirmed.Text() != "'api/login.go'" {
		t.Errorf("unconfirmed Site.Text() = %q, want 'api/login.go'", unconfirmed.Text())
	}

	for _, bad := range []Site{
		NewSite("../secret.go", 10),
		NewSite("tokens/q8Zr4LmP0xT7vK2nW9yB3cHd.json", 1),
		NewSite("/etc/passwd", 1),
		NewSite("api/login.go", -1),
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("bad Site %+v unexpectedly passed Validate()", bad)
		}
	}

	sl := NewSiteList([]Site{NewSite("tokens/q8Zr4LmP0xT7vK2nW9yB3cHd.json", 1), NewSite("api/login.go", 88)}, 0)
	bound, err := Bind(sl)
	if err != nil {
		t.Fatalf("SiteList.Bind: %v", err)
	}
	if got := bound.Text(); got != "'api/login.go:88' and 1 more" {
		t.Errorf("bound SiteList = %q, want secret path counted into more", got)
	}
	if _, err := Bind(NewSiteList([]Site{NewSite("tokens/q8Zr4LmP0xT7vK2nW9yB3cHd.json", 1)}, 0)); !errors.Is(err, ErrNoSitesLeft) {
		t.Errorf("all-secret SiteList gave %v, want ErrNoSitesLeft", err)
	}
	five, err := Bind(NewSiteList([]Site{
		NewSite("a.go", 1), NewSite("b.go", 2), NewSite("c.go", 3), NewSite("d.go", 4), NewSite("e.go", 5),
	}, 0))
	if err != nil {
		t.Fatalf("five-site SiteList.Bind: %v", err)
	}
	if got, want := five.Text(), "'a.go:1', 'b.go:2', 'c.go:3', 'd.go:4' and 1 more"; got != want {
		t.Errorf("five-site SiteList = %q, want %q", got, want)
	}
}

func TestSlotSigDelta_RefusesAngleBracketsForValidate(t *testing.T) {
	for _, good := range []SigDelta{
		"(ctx, string)",
		"(self, default: List[str]=) : bool",
		"2 parameters",
	} {
		if err := good.Validate(); err != nil {
			t.Errorf("good SigDelta %q refused: %v", good, err)
		}
	}
	for _, bad := range []SigDelta{
		"(Vec<int>)",
		"func(a) -> int",
		"https://example.com/a",
		"",
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("bad SigDelta %q unexpectedly passed Validate()", bad)
		}
	}
}
