package wiregraph

import "strconv"

// Note is one key that no longer reads alike on both ends. Every string of it
// is a name a file declares, a type or number beside it, or a path.
type Note struct {
	Class Class
	Kind  Kind
	// Key is the name on the wire before the change, and To the one after it.
	Key, To string
	// Was and Now are the types, or a proto field's numbers.
	Was, Now string
	// Reader is a line that has the key as it was, zero where none is needed,
	// and More how many files have it besides.
	Reader Site
	More   int

	line int // the key's own, in the changed file
}

func (d drift) note() Note {
	n := Note{Class: d.class, Kind: d.was.kind, Key: d.was.name, To: d.now.name, Was: d.was.class, Now: d.now.class, line: d.now.line}
	if d.class == Renumbered {
		n.Was, n.Now = strconv.Itoa(d.was.num), strconv.Itoa(d.now.num)
	}
	return n
}

// Rule is the id a guardrail's note of this class is kept under.
func (n Note) Rule() string {
	switch n.Class {
	case Renamed:
		return "wire-renamed"
	case Removed:
		return "wire-removed"
	case Retyped:
		return "wire-retyped"
	case Omitted:
		return "wire-omitted"
	case ZeroKept, ZeroDropped:
		return "wire-zero-value"
	case Renumbered:
		return "wire-renumbered"
	}
	return "wire-client-skew"
}

func (n Note) noun() string {
	if n.Kind == JSON {
		return "json key"
	}
	return string(n.Kind) + " field"
}

// what is the change, and on the other end's side of it, given how that end
// is called.
func (n Note) what(reader string) string {
	key := n.noun() + " " + n.Key
	switch n.Class {
	case Renamed:
		return key + " renamed to " + n.To + "; " + reader + " still has " + n.Key
	case Removed:
		return key + " removed; " + reader + " still has it"
	case Retyped:
		if n.Kind == Proto {
			return key + " changed from " + n.Was + " to " + n.Now + " under one number; bytes already sent do not read as the new type"
		}
		return key + " now a " + n.Now + ", before a " + n.Was + "; " + reader + " declares a " + n.Was
	case Omitted:
		return key + " now left out where empty; " + reader + " declares it always present"
	case ZeroKept:
		return key + " under omitempty: encoding/json/v2 writes its zero value, which encoding/json left out"
	case ZeroDropped:
		return key + " under omitempty: encoding/json leaves out its zero value, which encoding/json/v2 wrote"
	case Renumbered:
		return key + " renumbered from " + n.Was + " to " + n.Now + "; bytes already sent carry " + n.Was
	case ClientSkew:
		return key + " changed; the web client has the new name and the mobile app, " + reader + ", the old one"
	}
	return key + " changed; mobile versions already installed read the old one, as " + reader + " did at the last commit"
}

// Texts are the note in words, the fullest first: one that has the reader's
// place, then one that does not, for a place a note cannot carry.
func (n Note) Texts() [2]string {
	more := ""
	if n.More > 0 {
		more = ", as in " + strconv.Itoa(n.More) + " more"
	}
	return [2]string{n.what(n.Reader.String()) + more, n.what("another file") + more}
}

// Bare is the note with no name and no path in it, for a record that keeps
// neither.
func (n Note) Bare() string {
	switch n.Class {
	case ZeroKept, ZeroDropped:
		return "a zero value the two json packages encode apart"
	case Renumbered:
		return "a proto field renumbered"
	case Retyped:
		if n.Kind == Proto {
			return "a proto field retyped under one number"
		}
	case ClientSkew, InstalledApp:
		return "a " + n.noun() + " the web and the mobile clients have apart"
	}
	return "a " + n.noun() + " another file has as it was before the change"
}
