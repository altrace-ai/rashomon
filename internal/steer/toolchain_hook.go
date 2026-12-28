package steer

// ToolchainAdvisory is one thing a toolchain check says of an edit, in this
// package's own words so that it imports no reader of a project.
type ToolchainAdvisory struct {
	Kind, Runtime, Construct, Rewrite, Version, Source string
}

// ToolchainHook is the toolchain checks a caller plugs in around an edit. The
// zero value has none, and asking it costs nothing.
type ToolchainHook struct {
	// PreEdit is what to say before rel, now src, is edited.
	PreEdit func(rel string, src []byte) []string
	// PostEdit is what is wrong with rel, now src, once the texts from were
	// replaced by to, or the file written whole.
	PostEdit func(rel string, src []byte, from, to []string, whole bool) []ToolchainAdvisory
}

// CheckPreEdit is PreEdit's answer, nil where there is none.
func (h ToolchainHook) CheckPreEdit(rel string, src []byte) []string {
	if h.PreEdit == nil {
		return nil
	}
	return h.PreEdit(rel, src)
}

// CheckPostEdit is PostEdit's answer, nil where there is none.
func (h ToolchainHook) CheckPostEdit(rel string, src []byte, from, to []string, whole bool) []ToolchainAdvisory {
	if h.PostEdit == nil {
		return nil
	}
	return h.PostEdit(rel, src, from, to, whole)
}
