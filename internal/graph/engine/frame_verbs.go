package engine

// HasMutatingTarget reports whether f contains at least one target phrase not
// governed solely by a "verify" clause.
func (f Frame) HasMutatingTarget() bool {
	for _, p := range f.Targets {
		if p.VerbClass != "verify" {
			return true
		}
	}
	return false
}

// ReadOnly reports whether every extracted verb is an inspection or show verb,
// with zero mutating/verify/doc/unmapped clauses or additions.
func (f Frame) ReadOnly() bool {
	if f.hasUnmappedClause || len(f.rawVerbs) == 0 || len(f.Additions) > 0 {
		return false
	}
	for _, v := range f.rawVerbs {
		switch verbClass.get()[low(v)] {
		case "inspect", "show":
		default:
			return false
		}
	}
	return true
}

func tagVerbClass(ps []Phrase, cls string) []Phrase {
	for i := range ps {
		ps[i].VerbClass = cls
	}
	return ps
}
