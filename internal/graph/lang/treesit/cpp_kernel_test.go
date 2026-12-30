package treesit

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestKernelSyscallDefine_DeclsCallsRefsAndUnify(t *testing.T) {
	files := map[string]string{
		"include/linux/syscalls.h": `
#ifndef _LINUX_SYSCALLS_H
#define _LINUX_SYSCALLS_H
asmlinkage long sys_getpid(void);
asmlinkage long sys_open(const char __user *filename, int flags, umode_t mode);
asmlinkage long sys_mmap_pgoff(unsigned long addr, unsigned long len,
	unsigned long prot, unsigned long flags, unsigned long fd, unsigned long pgoff);
#endif
`,
		"include/linux/compat.h": `
#ifndef _LINUX_COMPAT_H
#define _LINUX_COMPAT_H
asmlinkage long compat_sys_open(const char __user *filename, int flags, umode_t mode);
#endif
`,
		"fs/open.c": `#include "linux/syscalls.h"
#include "linux/compat.h"

long do_sys_open(int dfd, const char __user *filename, int flags, umode_t mode) {
	return 0;
}

static int open_audit_cb(void) {
	return 0;
}

static void register_cb(int (*fn)(void)) {}

static int shadow(int x) { return x; }

SYSCALL_DEFINE0(getpid)
{
	return 1;
}

SYSCALL_DEFINE3(open, const char __user *, filename, int, flags, umode_t, shadow)
{
	register_cb(open_audit_cb);
	return do_sys_open(0, filename, flags, shadow);
}

COMPAT_SYSCALL_DEFINE3(open, const char __user *, filename, int, flags, umode_t, mode)
{
	return do_sys_open(0, filename, flags, mode);
}
`,
		"mm/mmap.c": `#include "linux/syscalls.h"

unsigned long ksys_mmap_pgoff(unsigned long addr, unsigned long len,
	unsigned long prot, unsigned long flags, unsigned long fd, unsigned long pgoff)
{
	return addr;
}

SYSCALL_DEFINE6(mmap_pgoff, unsigned long, addr, unsigned long, len,
	unsigned long, prot, unsigned long, flags, unsigned long, fd,
	unsigned long, pgoff)
{
	return ksys_mmap_pgoff(addr, len, prot, flags, fd, pgoff);
}
`,
		"arch/x86/entry/syscall_64.c": `#include "linux/syscalls.h"
#include "linux/compat.h"

long invoke_open(const char __user *p) {
	return sys_open(p, 0, 0) + compat_sys_open(p, 0, 0);
}

const void *sys_call_table[] __ro_after_init = {
	sys_getpid,
	sys_open,
	sys_mmap_pgoff,
};
`,
	}

	root, names := tree(t, files)
	r := Resolver{Of: "cpp", Units: []string{"."}}
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}

	decls := edges(recs, graph.Declares)
	for _, want := range []string{
		"file:fs/open.c declares sym:cpp:.:func:fs/open.sys_getpid",
		"file:fs/open.c declares sym:cpp:.:func:fs/open.__se_sys_getpid",
		"file:fs/open.c declares sym:cpp:.:func:fs/open.sys_open",
		"file:fs/open.c declares sym:cpp:.:func:fs/open.__se_sys_open",
		"file:fs/open.c declares sym:cpp:.:func:fs/open.compat_sys_open",
		"file:fs/open.c declares sym:cpp:.:func:fs/open.__se_compat_sys_open",
		"file:mm/mmap.c declares sym:cpp:.:func:mm/mmap.sys_mmap_pgoff",
		"file:mm/mmap.c declares sym:cpp:.:func:mm/mmap.__se_sys_mmap_pgoff",
		"file:arch/x86/entry/syscall_64.c declares sym:cpp:.:const:arch/x86/entry/syscall_64.sys_call_table",
	} {
		if !slices.Contains(decls, want) {
			t.Errorf("missing declaration edge %q in:\n  %s", want, strings.Join(decls, "\n  "))
		}
	}

	// Verify sig and arity on synthesized SYSCALL_DEFINE0, SYSCALL_DEFINE3, and SYSCALL_DEFINE6 nodes.
	sigs := map[graph.ID]string{}
	arities := map[graph.ID]string{}
	for _, rec := range recs {
		if rec.Node != nil && rec.Node.Kind == "sym" {
			sigs[rec.Node.ID] = rec.Node.Attrs["sig"]
			arities[rec.Node.ID] = rec.Node.Attrs["arity_min"] + ".." + rec.Node.Attrs["arity_max"]
		}
	}
	if got := sigs["sym:cpp:.:func:fs/open.sys_getpid"]; got != "()" {
		t.Errorf("sys_getpid sig = %q, want ()", got)
	}
	if got := arities["sym:cpp:.:func:fs/open.sys_getpid"]; got != "0..0" {
		t.Errorf("sys_getpid arity = %q, want 0..0", got)
	}
	if got := sigs["sym:cpp:.:func:fs/open.sys_open"]; got != "(filename, flags, shadow)" {
		t.Errorf("sys_open sig = %q, want (filename, flags, shadow)", got)
	}
	if got := arities["sym:cpp:.:func:fs/open.sys_open"]; got != "3..3" {
		t.Errorf("sys_open arity = %q, want 3..3", got)
	}
	if got := sigs["sym:cpp:.:func:mm/mmap.sys_mmap_pgoff"]; got != "(addr, len, prot, flags, fd, pgoff)" {
		t.Errorf("sys_mmap_pgoff sig = %q, want (addr, len, prot, flags, fd, pgoff)", got)
	}

	callEdges := edges(recs, graph.Calls)
	for _, want := range []string{
		"sym:cpp:.:func:fs/open.__se_sys_getpid calls sym:cpp:.:func:fs/open.sys_getpid",
		"sym:cpp:.:func:fs/open.__se_sys_open calls sym:cpp:.:func:fs/open.sys_open",
		"sym:cpp:.:func:fs/open.sys_open calls sym:cpp:.:func:fs/open.do_sys_open",
		"sym:cpp:.:func:fs/open.sys_open calls sym:cpp:.:func:fs/open.register_cb",
		"sym:cpp:.:func:fs/open.__se_compat_sys_open calls sym:cpp:.:func:fs/open.compat_sys_open",
		"sym:cpp:.:func:fs/open.compat_sys_open calls sym:cpp:.:func:fs/open.do_sys_open",
		"sym:cpp:.:func:mm/mmap.__se_sys_mmap_pgoff calls sym:cpp:.:func:mm/mmap.sys_mmap_pgoff",
		"sym:cpp:.:func:mm/mmap.sys_mmap_pgoff calls sym:cpp:.:func:mm/mmap.ksys_mmap_pgoff",
		// Cross-file callers through unified include/linux/{syscalls,compat}.h prototypes:
		"sym:cpp:.:func:arch/x86/entry/syscall_64.invoke_open calls sym:cpp:.:func:fs/open.sys_open",
		"sym:cpp:.:func:arch/x86/entry/syscall_64.invoke_open calls sym:cpp:.:func:fs/open.compat_sys_open",
	} {
		if !slices.Contains(callEdges, want) {
			t.Errorf("missing call edge %q in:\n  %s", want, strings.Join(callEdges, "\n  "))
		}
	}

	refEdges := edges(recs, graph.References)
	for _, want := range []string{
		// Callback inside SYSCALL_DEFINE3 body attributed to sys_open:
		"sym:cpp:.:func:fs/open.sys_open references sym:cpp:.:func:fs/open.open_audit_cb",
		// Syscall table with __ro_after_init referencing unified syscall definitions:
		"sym:cpp:.:const:arch/x86/entry/syscall_64.sys_call_table references sym:cpp:.:func:fs/open.sys_getpid",
		"sym:cpp:.:const:arch/x86/entry/syscall_64.sys_call_table references sym:cpp:.:func:fs/open.sys_open",
		"sym:cpp:.:const:arch/x86/entry/syscall_64.sys_call_table references sym:cpp:.:func:mm/mmap.sys_mmap_pgoff",
	} {
		if !slices.Contains(refEdges, want) {
			t.Errorf("missing reference edge %q in:\n  %s", want, strings.Join(refEdges, "\n  "))
		}
	}
	// Parameter 'shadow' in SYSCALL_DEFINE3(open, ..., shadow) must bind locally and NOT reference static int shadow(int).
	badRef := "sym:cpp:.:func:fs/open.sys_open references sym:cpp:.:func:fs/open.shadow"
	if slices.Contains(refEdges, badRef) {
		t.Errorf("unexpected shadowed parameter reference edge %q", badRef)
	}
}

func TestKernelSectionMacros_VtablesVarsAndFuncs(t *testing.T) {
	files := map[string]string{
		"security/selinux/hooks.c": `
static int selinux_binder_set_context_mgr(void) { return 0; }
static int selinux_bpf(void) { return 0; }
static unsigned int selinux_ip_postroute(void) { return 0; }

static struct security_hook_list selinux_hooks[] __ro_after_init = {
	LSM_HOOK_INIT(binder_set_context_mgr, selinux_binder_set_context_mgr),
	LSM_HOOK_INIT(bpf, selinux_bpf),
};

static const struct nf_hook_ops selinux_nf_ops[] __ro_after_init = {
	{ .hook = selinux_ip_postroute },
};

static int selinux_enforcing_boot __initdata = 1;
static int selinux_checkreqprot __read_mostly = 0;
static const char selinux_banner[] __initconst = "SELinux";
static struct kmem_cache *inode_security_cache __section(".data..ro_after_init") = 0;
static int per_cpu_slot __aligned(64) = 0;

typedef unsigned int __bitwise gfp_t;
typedef unsigned int slab_flags_t __bitwise;

struct selinux_state __randomize_layout {
	int initialized;
};

int selinux_early_proto(char __user *buf, int flags __maybe_unused) __init;

static int __init selinux_init(char __user *buf, int flags __maybe_unused)
{
	return selinux_bpf();
}

static void selinux_exit(void) __exit
{
	selinux_binder_set_context_mgr();
}
`,
	}

	root, names := tree(t, files)
	r := Resolver{Of: "cpp", Units: []string{"security"}}
	recs, err := r.Extract(root, claimedBy(r, names), graph.RevCommit("C1"))
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}

	decls := edges(recs, graph.Declares)
	for _, want := range []string{
		"file:security/selinux/hooks.c declares sym:cpp:security:var:selinux/hooks.selinux_hooks",
		"file:security/selinux/hooks.c declares sym:cpp:security:const:selinux/hooks.selinux_nf_ops",
		"file:security/selinux/hooks.c declares sym:cpp:security:var:selinux/hooks.selinux_enforcing_boot",
		"file:security/selinux/hooks.c declares sym:cpp:security:var:selinux/hooks.selinux_checkreqprot",
		"file:security/selinux/hooks.c declares sym:cpp:security:const:selinux/hooks.selinux_banner",
		"file:security/selinux/hooks.c declares sym:cpp:security:var:selinux/hooks.inode_security_cache",
		"file:security/selinux/hooks.c declares sym:cpp:security:var:selinux/hooks.per_cpu_slot",
		"file:security/selinux/hooks.c declares sym:cpp:security:type:selinux/hooks.gfp_t",
		"file:security/selinux/hooks.c declares sym:cpp:security:type:selinux/hooks.slab_flags_t",
		"file:security/selinux/hooks.c declares sym:cpp:security:type:selinux/hooks.selinux_state",
		"file:security/selinux/hooks.c declares sym:cpp:security:func:selinux/hooks.selinux_early_proto",
		"file:security/selinux/hooks.c declares sym:cpp:security:func:selinux/hooks.selinux_init",
		"file:security/selinux/hooks.c declares sym:cpp:security:func:selinux/hooks.selinux_exit",
	} {
		if !slices.Contains(decls, want) {
			t.Errorf("missing declaration %q in:\n  %s", want, strings.Join(decls, "\n  "))
		}
	}

	for _, d := range decls {
		for _, forbidden := range []string{"__ro_after_init", "__initdata", "__read_mostly", "__initconst", "__init", "__exit", "__section", "__aligned", "__bitwise", "__randomize_layout"} {
			if strings.HasSuffix(d, "."+forbidden) {
				t.Errorf("section/attribute macro leaked as symbol name: %q", d)
			}
		}
	}

	// Verify parameter names stripped __user and trailing __maybe_unused cleanly.
	for _, rec := range recs {
		if rec.Node != nil && rec.Node.ID == "sym:cpp:security:func:selinux/hooks.selinux_init" {
			if got := rec.Node.Attrs["sig"]; got != "(buf, flags)" {
				t.Errorf("selinux_init sig = %q, want (buf, flags)", got)
			}
		}
	}

	refEdges := edges(recs, graph.References)
	for _, want := range []string{
		"sym:cpp:security:var:selinux/hooks.selinux_hooks references sym:cpp:security:func:selinux/hooks.selinux_binder_set_context_mgr",
		"sym:cpp:security:var:selinux/hooks.selinux_hooks references sym:cpp:security:func:selinux/hooks.selinux_bpf",
		"sym:cpp:security:const:selinux/hooks.selinux_nf_ops references sym:cpp:security:func:selinux/hooks.selinux_ip_postroute",
	} {
		if !slices.Contains(refEdges, want) {
			t.Errorf("missing vtable reference edge %q in:\n  %s", want, strings.Join(refEdges, "\n  "))
		}
	}

	callEdges := edges(recs, graph.Calls)
	for _, want := range []string{
		"sym:cpp:security:func:selinux/hooks.selinux_init calls sym:cpp:security:func:selinux/hooks.selinux_bpf",
		"sym:cpp:security:func:selinux/hooks.selinux_exit calls sym:cpp:security:func:selinux/hooks.selinux_binder_set_context_mgr",
	} {
		if !slices.Contains(callEdges, want) {
			t.Errorf("missing __init/__exit call edge %q in:\n  %s", want, strings.Join(callEdges, "\n  "))
		}
	}
}

func TestKernelMacros_MalformedAndFuzzInvariants(t *testing.T) {
	cases := []string{
		"SYSCALL_DEFINE0(getpid) { return 0; }\n",
		"SYSCALL_DEFINE1(close, unsigned int, fd) __latent_entropy { return 0; }\n",
		"COMPAT_SYSCALL_DEFINE2(truncate, const char __user *, path, compat_off_t, length) { return 0; }\n",
		// Malformed / non-definition macro forms must not synthesize bogus functions or panic:
		"SYSCALL_DEFINE3(open, int, fd);\n",
		"SYSCALL_DEFINE3(open, int, fd) { return 0; }\n",
		"SYSCALL_DEFINE0(123) { return 0; }\n",
		"SYSCALL_DEFINE1(bad, int, 42) { return 0; }\n",
		"class K { SYSCALL_DEFINE0(in_class) { return 0; } };\n",
		"__init MACRO_CALL(foo);\n",
		"static struct ops t[] __ro_after_init = { a, b };\n",
	}
	for _, src := range cases {
		scanInvariants(t, "a.c", src)
		without, err := Scan("a.c", []byte(src))
		with, cerr := scanFile("a.c", []byte(src), true)
		with.calls, with.binds, with.exports, with.spans, with.refs = nil, nil, nil, nil, nil
		with.mayCalls, with.fnRefs = nil, nil
		if !reflect.DeepEqual(err, cerr) || !reflect.DeepEqual(without, with) {
			t.Fatalf("Scan vs scanFile mismatch on %q:\nwithout: %+v (%v)\nwith: %+v (%v)", src, without, err, with, cerr)
		}
		for i := range src {
			_, _ = scanFile("a.c", []byte(src[:i]), true)
		}
	}

	// Specifically verify malformed arity SYSCALL_DEFINE3(open, int, fd) {} declared nothing.
	f, err := Scan("a.c", []byte("SYSCALL_DEFINE3(open, int, fd) { return 0; }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Decls) != 0 {
		t.Errorf("malformed arity SYSCALL_DEFINE3 emitted decls: %+v", f.Decls)
	}
}
