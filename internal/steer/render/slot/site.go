package slot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
)

const (
	maxSiteLine    = 1_000_000
	maxListedSites = 3
)

// ErrNoSitesLeft is returned when every site in a SiteList failed screening.
var ErrNoSitesLeft = errors.New("slot: no non-secret sites left")

// Site is a project-relative caller or contract location: 'path/to/file.go:88'
// when Line > 0, or 'path/to/file.go' when Line == 0. Delegating to Path
// inherits full secret-shape, relative-path, and traversal checks (STR-13).
type Site struct {
	path Path
	line int
}

// NewSite constructs a Site from a project-relative path and 1-based line (or 0).
func NewSite(rel string, line int) Site { return Site{path: Path(rel), line: line} }

func (s Site) Path() Path { return s.path }
func (s Site) Line() int  { return s.line }

func (s Site) Validate() error {
	if err := s.path.Validate(); err != nil {
		return err
	}
	return inRange("site line", s.line, 0, maxSiteLine)
}

func (s Site) Text() string {
	if s.line <= 0 {
		return s.path.Text()
	}
	return quoted(string(s.path) + ":" + strconv.Itoa(s.line))
}

func (s Site) bind() (Value, error) { return checked(s, s.Validate()) }

// SiteList is a bounded list of Sites with an overflow count.
type SiteList struct {
	sites []Site
	more  int
}

// NewSiteList constructs a SiteList from sites and an additional overflow count.
func NewSiteList(sites []Site, more int) SiteList {
	return SiteList{sites: sites, more: more}
}

func (l SiteList) Sites() []Site { return l.sites }
func (l SiteList) More() int     { return l.more }

func (l SiteList) Validate() error {
	if l.more < 0 {
		return errors.New("slot: site list has a negative count")
	}
	if len(l.sites) == 0 && l.more == 0 {
		return ErrNoSitesLeft
	}
	for _, s := range l.sites {
		if err := s.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (l SiteList) Text() string {
	shown, more := l.sites, l.more
	if len(shown) > maxListedSites {
		more += len(shown) - maxListedSites
		shown = shown[:maxListedSites]
	}
	parts := make([]string, len(shown))
	for i, s := range shown {
		parts[i] = s.Text()
	}
	out := strings.Join(parts, ", ")
	if more > 0 {
		out += " and " + strconv.Itoa(more) + " more"
	}
	return out
}

func (l SiteList) bind() (Value, error) {
	if l.more < 0 {
		return nil, errors.New("slot: site list has a negative count")
	}
	kept := make([]Site, 0, len(l.sites))
	more := l.more
	for _, s := range l.sites {
		err := s.Validate()
		switch {
		case errors.Is(err, ErrSecretShaped):
			more++
		case err != nil:
			return nil, err
		default:
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		return nil, ErrNoSitesLeft
	}
	if len(kept) > maxListedSites {
		more += len(kept) - maxListedSites
		kept = kept[:maxListedSites]
	}
	return SiteList{sites: kept, more: more}, nil
}

// SigDelta is a reader-normalized signature or parameter summary, forbidding
// '<', '>', backticks, quotes, URL schemes, hosts, and secret-shaped words.
type SigDelta string

var sigDeltaRE = &lazyRegexp{pattern: `^[A-Za-z0-9 ,._:*=\[\]()/-]{1,96}$`}

func (d SigDelta) Validate() error {
	s := string(d)
	if err := charset("signature summary", s, sigDeltaRE); err != nil {
		return err
	}
	if strings.Contains(s, "//") || urlSchemeRE.get().MatchString(s) {
		return errors.New("slot: signature summary holds a comment or URL scheme")
	}
	if err := RefuseHosts(s); err != nil {
		return errors.New("slot: signature summary names a host")
	}
	if err := denied("signature summary", s); err != nil {
		return err
	}
	if secretshape.Secretish(s) {
		return fmt.Errorf("%w: signature summary holds a secret-shaped word", ErrSecretShaped)
	}
	return nil
}

func (d SigDelta) Text() string         { return quoted(string(d)) }
func (d SigDelta) bind() (Value, error) { return checked(d, d.Validate()) }
