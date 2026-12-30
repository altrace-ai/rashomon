package treesit

import (
	"slices"
	"strings"
)

// isSyscallDefineCpp reports whether s names a Linux kernel SYSCALL_DEFINE[0-6]
// or COMPAT_SYSCALL_DEFINE[0-6] entry-point macro.
func isSyscallDefineCpp(s string) bool {
	_, _, ok := parseSyscallNameCpp(s)
	return ok
}

// parseSyscallNameCpp parses SYSCALL_DEFINE[0-6] and COMPAT_SYSCALL_DEFINE[0-6]
// into its compat flag and parameter arity (0..6).
func parseSyscallNameCpp(s string) (compat bool, arity int, ok bool) {
	const (
		stdPrefix    = "SYSCALL_DEFINE"
		compatPrefix = "COMPAT_SYSCALL_DEFINE"
	)
	var tail byte
	switch {
	case len(s) == len(stdPrefix)+1 && strings.HasPrefix(s, stdPrefix):
		tail = s[len(stdPrefix)]
	case len(s) == len(compatPrefix)+1 && strings.HasPrefix(s, compatPrefix):
		compat = true
		tail = s[len(compatPrefix)]
	default:
		return false, 0, false
	}
	if tail < '0' || tail > '6' {
		return false, 0, false
	}
	return compat, int(tail - '0'), true
}

// isKernelAttrCpp reports whether s is a bare Linux kernel section, placement,
// alignment, or sparse address-space attribute macro that may precede or trail
// a C/C++ declarator without naming the declared symbol.
func isKernelAttrCpp(s string) bool {
	if len(s) < 5 || s[0] != '_' || s[1] != '_' {
		return false
	}
	switch s {
	case "__ro_after_init", "__read_mostly",
		"__init", "__exit", "__initdata", "__exitdata", "__initconst", "__exit_call",
		"__meminit", "__meminitdata", "__meminitconst", "__memexit", "__memexitdata", "__memexitconst",
		"__ref", "__refdata", "__refconst",
		"__init_or_module", "__initdata_or_module", "__initconst_or_module",
		"__cacheline_aligned", "____cacheline_aligned",
		"__cacheline_aligned_in_smp", "____cacheline_aligned_in_smp",
		"__page_aligned_data", "__page_aligned_bss",
		"__user", "__kernel", "__iomem", "__percpu", "__rcu", "__force", "__bitwise",
		"__visible", "__used", "__unused", "__maybe_unused", "__always_unused",
		"__must_check", "__weak", "__cold", "__hot", "__sched", "__cpuidle",
		"__lockfunc", "__kprobes", "__nokprobes", "__notrace",
		"__latent_entropy", "__randomize_layout", "__no_randomize_layout":
		return true
	}
	return false
}

// isKernelAttrCallCpp reports whether token i opens a parameterized Linux
// kernel section, alignment, or sparse lock attribute macro such as
// __section(".data..ro_after_init") or __aligned(64).
func (r *reader) isKernelAttrCallCpp(i int) bool {
	if !r.is(i+1, "(") {
		return false
	}
	s := r.text(i)
	if len(s) < 8 || s[0] != '_' || s[1] != '_' {
		return false
	}
	switch s {
	case "__section", "__aligned", "__printf", "__scanf",
		"__acquires", "__releases", "__must_hold", "__guarded_by",
		"__alloc_size", "__assume_aligned":
		return true
	}
	return false
}

// afterModsCpp advances i past leading declaration modifiers and Linux kernel
// placement attributes (inline, export, asmlinkage, __init, __section(...)).
func (r *reader) afterModsCpp(i, end int) int {
	for i < end {
		switch {
		case r.in(i, "inline", "export", "asmlinkage"), isKernelAttrCpp(r.text(i)):
			i++
		case r.in(i, "__attribute__", "__declspec", "alignas") && r.is(i+1, "("),
			r.isKernelAttrCallCpp(i):
			i = r.past(i + 1)
		default:
			return i
		}
	}
	return i
}

// afterKernelAttrsCpp advances i past any C/C++ or Linux kernel attribute
// tokens in [i, end).
func (r *reader) afterKernelAttrsCpp(i, end int) int {
	for i < end {
		switch {
		case isKernelAttrCpp(r.text(i)):
			i++
		case r.in(i, "__attribute__", "__declspec", "alignas") && r.is(i+1, "("),
			r.isKernelAttrCallCpp(i):
			i = r.past(i + 1)
		default:
			return i
		}
	}
	return i
}

// attrsOnlyCpp reports whether [from, to) is non-empty and consists solely of
// C/C++ or Linux kernel attribute modifiers.
func (r *reader) attrsOnlyCpp(from, to int) bool {
	return from < to && r.afterKernelAttrsCpp(from, to) == to
}

type syscallDefCpp struct {
	arity      int
	macroTok   int
	nameTok    int
	primary    string
	wrapper    string
	closeParen int
	openBrace  int
	closeBrace int
	params     params
	paramToks  []int
}

// parseSyscallCpp parses a SYSCALL_DEFINE[0-6] or COMPAT_SYSCALL_DEFINE[0-6]
// definition with a { ... } body opening at token i.
func parseSyscallCpp(r *reader, i, end int) (syscallDefCpp, bool) {
	compat, arity, ok := parseSyscallNameCpp(r.text(i))
	if !ok || i+1 >= end || !r.is(i+1, "(") {
		return syscallDefCpp{}, false
	}
	openParen := i + 1
	closeParen := r.t[openParen].pair
	if closeParen <= openParen || closeParen >= end {
		return syscallDefCpp{}, false
	}
	openBrace := r.afterKernelAttrsCpp(closeParen+1, end)
	if openBrace >= end || !r.is(openBrace, "{") {
		return syscallDefCpp{}, false
	}
	closeBrace := r.t[openBrace].pair
	if closeBrace <= openBrace || closeBrace >= end {
		return syscallDefCpp{}, false
	}
	parts := r.parts(openParen, true)
	if len(parts) != 1+2*arity || parts[0][1] != parts[0][0]+1 || !r.isWord(parts[0][0]) {
		return syscallDefCpp{}, false
	}
	nameTok := parts[0][0]
	base := r.text(nameTok)
	if base == "" || keywordCpp(base) || slices.Contains(builtinCpp, base) || isKernelAttrCpp(base) {
		return syscallDefCpp{}, false
	}
	var ps []param
	var pToks []int
	for m := 0; m < arity; m++ {
		pName, pTok, valid := syscallParamNameCpp(r, parts[2+2*m][0], parts[2+2*m][1])
		if !valid {
			return syscallDefCpp{}, false
		}
		ps = append(ps, param{name: pName})
		pToks = append(pToks, pTok)
	}
	primary, wrapper := "sys_"+base, "__se_sys_"+base
	if compat {
		primary, wrapper = "compat_sys_"+base, "__se_compat_sys_"+base
	}
	return syscallDefCpp{
		arity:      arity,
		macroTok:   i,
		nameTok:    nameTok,
		primary:    primary,
		wrapper:    wrapper,
		closeParen: closeParen,
		openBrace:  openBrace,
		closeBrace: closeBrace,
		params:     listed(ps),
		paramToks:  pToks,
	}, true
}

func syscallParamNameCpp(r *reader, lo, hi int) (string, int, bool) {
	tok := -1
	for k := lo; k < hi; {
		if r.in(k, "__attribute__", "__declspec", "alignas") && r.is(k+1, "(") || r.isKernelAttrCallCpp(k) {
			k = r.past(k + 1)
			continue
		}
		if r.isWord(k) && !isKernelAttrCpp(r.text(k)) && !keywordCpp(r.text(k)) && !slices.Contains(builtinCpp, r.text(k)) {
			tok = k
		}
		k = r.past(k)
	}
	if tok < 0 {
		return "", -1, false
	}
	return r.text(tok), tok, true
}

// syscallCpp synthesizes sys_<name> / __se_sys_<name> (or compat_sys_<name> /
// __se_compat_sys_<name>) function declarations for a top-level Linux kernel
// SYSCALL_DEFINE[0-6] or COMPAT_SYSCALL_DEFINE[0-6] definition.
func (r *reader) syscallCpp(x extent, i, end int, scope, class string) (int, bool) {
	if class != "" {
		return 0, false
	}
	sd, ok := parseSyscallCpp(r, i, end)
	if !ok {
		return 0, false
	}
	r.add("func", scope, sd.primary, extent{from: x.from, name: sd.nameTok, last: sd.closeBrace}, sd.params, true)
	r.add("func", scope, sd.wrapper, extent{from: x.from, name: sd.macroTok, last: sd.closeParen}, sd.params, true)
	return sd.closeBrace + 1, true
}

// bindSyscallCpp binds the parameter identifiers of a SYSCALL_DEFINE* body as
// locals spanning the body block during scopesCpp.
func (c *callerCpp) bindSyscallCpp(i int) (int, bool) {
	if !c.named[i] || !isSyscallDefineCpp(c.text(i)) {
		return 0, false
	}
	sd, ok := parseSyscallCpp(c.reader, i, len(c.t))
	if !ok {
		return 0, false
	}
	for _, pTok := range sd.paramToks {
		c.bind(c.text(pTok), extentOf{pTok, sd.closeBrace}, 0)
	}
	return sd.openBrace - 1, true
}

// callSyscallCpp records the wrapper-to-handler edge (__se_sys_<name> ->
// sys_<name>) and advances past the macro header to the opening body brace so
// every call and value reference inside { ... } is attributed to sys_<name>.
func (c *callerCpp) callSyscallCpp(i int) (int, bool) {
	if !c.named[i] || !isSyscallDefineCpp(c.text(i)) {
		return 0, false
	}
	sd, ok := parseSyscallCpp(c.reader, i, len(c.t))
	if !ok {
		return 0, false
	}
	c.f.calls = append(c.f.calls, Call{
		Name: sd.primary,
		At:   c.t[sd.macroTok].at,
		Line: c.t[sd.macroTok].line,
		Argc: sd.arity,
	})
	return sd.openBrace, true
}
