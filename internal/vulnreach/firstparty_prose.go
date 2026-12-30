package vulnreach

import (
	"path"
	"slices"
	"strings"
)

// subsysTable is the directories the first words of a kernel commit's subject
// stand for: " word word =dir|dir", the directory of today first and those it
// had before, or shares its subject with, after it. It is one constant string
// so that nothing is built at init (RES-2).
const subsysTable = `
 io_uring =io_uring
 mm slub slab vmalloc hugetlb memcg swap =mm
 btrfs =fs/btrfs
 ext4 =fs/ext4
 xfs =fs/xfs
 f2fs =fs/f2fs
 nfsd =fs/nfsd
 nfs nfsv4 pnfs =fs/nfs
 ksmbd smb/server =fs/smb/server|fs/ksmbd
 smb/client =fs/smb/client|fs/cifs
 cifs smb =fs/smb|fs/cifs
 ocfs2 =fs/ocfs2
 bcachefs =fs/bcachefs
 ceph =fs/ceph
 gfs2 =fs/gfs2
 afs =fs/afs
 ubifs =fs/ubifs
 ntfs3 =fs/ntfs3
 jfs =fs/jfs
 9p =fs/9p
 fuse =fs/fuse
 overlayfs ovl =fs/overlayfs
 erofs =fs/erofs
 exfat =fs/exfat
 squashfs =fs/squashfs
 udf =fs/udf
 isofs =fs/isofs
 fat =fs/fat
 proc =fs/proc
 eventpoll epoll pipe locks vfs fs =fs
 ipv4 tcp udp icmp ipmr fib nexthop inet =net/ipv4
 net/core skbuff sock rtnetlink netdev =net/core
 net/sched net_sched =net/sched
 bpf =kernel/bpf
 sched =kernel/sched
 rcu =kernel/rcu
 futex =kernel/futex|kernel/locking
 locking =kernel/locking
 cgroup =kernel/cgroup
 trace tracing fprobe kprobes ftrace =kernel/trace
 perf =kernel/events
 workqueue signal fork exit time hrtimer seccomp audit sysctl kernel =kernel
 selinux =security/selinux
 apparmor =security/apparmor
 smack =security/smack
 tomoyo =security/tomoyo
 landlock =security/landlock
 ima =security/integrity/ima
 evm =security/integrity/evm
 keys =security/keys
 lsm security =security
 drm amdgpu i915 nouveau =drivers/gpu/drm
 wifi ath9k ath10k ath11k ath12k iwlwifi mt76 brcmfmac =drivers/net/wireless|net/wireless|net/mac80211
 wireless cfg80211 nl80211 =net/wireless
 mac80211 =net/mac80211
 bluetooth =net/bluetooth|drivers/bluetooth
 ipv6 =net/ipv6
 netfilter nftables nf_tables =net/netfilter|net/ipv4/netfilter|net/ipv6/netfilter|net/bridge/netfilter
 sctp =net/sctp
 dccp =net/dccp
 tipc =net/tipc
 rds =net/rds
 vsock =net/vmw_vsock
 mptcp =net/mptcp
 rxrpc =net/rxrpc
 can =net/can|drivers/net/can
 nfc =net/nfc|drivers/nfc
 dsa =net/dsa|drivers/net/dsa
 bridge =net/bridge
 openvswitch =net/openvswitch
 xfrm =net/xfrm
 mlx5 net/mlx5 net/mlx5e =drivers/net/ethernet/mellanox/mlx5
 i40e =drivers/net/ethernet/intel/i40e
 ice =drivers/net/ethernet/intel/ice
 igb =drivers/net/ethernet/intel/igb
 ixgbe =drivers/net/ethernet/intel/ixgbe
 bnxt bnxt_en =drivers/net/ethernet/broadcom/bnxt
 virtio_net =drivers/net
 asoc =sound/soc
 alsa sound =sound
 usb =drivers/usb
 scsi =drivers/scsi
 nvme nvme-pci nvmet nvme-tcp =drivers/nvme
 ata libata =drivers/ata
 md dm raid1 raid5 raid10 bcache =drivers/md
 block blk-mq blk-cgroup =block
 hid =drivers/hid
 input =drivers/input
 media =drivers/media
 iio =drivers/iio
 gpio =drivers/gpio
 pinctrl =drivers/pinctrl
 clk =drivers/clk
 regulator =drivers/regulator
 spi =drivers/spi
 i2c =drivers/i2c
 pci =drivers/pci
 acpi =drivers/acpi
 iommu iommufd =drivers/iommu
 vfio =drivers/vfio
 rdma ib =drivers/infiniband|net/sunrpc/xprtrdma
 xen =drivers/xen|arch/x86/xen
 kvm =virt/kvm|arch/x86/kvm|arch/arm64/kvm
 arm64 =arch/arm64
 arm =arch/arm
 x86 =arch/x86
 powerpc =arch/powerpc
 s390 =arch/s390
 riscv =arch/riscv
 mips =arch/mips
 loongarch =arch/loongarch
 parisc =arch/parisc
 sparc =arch/sparc
 um =arch/um
`

// subsystem is what an advisory's subject line says it is about. dir is the
// first of dirs that holds a Prod file, "" where none does.
type subsystem struct {
	prefix, dir string
	dirs        []string
}

func subsysDirs(key string) []string {
	at := strings.Index(subsysTable, " "+key+" ")
	if key == "" || at < 0 {
		return nil
	}
	_, rest, _ := strings.Cut(subsysTable[at:], "=")
	line, _, _ := strings.Cut(rest, "\n")
	return strings.Split(line, "|")
}

// subjectWords is the first two words a subject line puts before a colon.
func subjectWords(adv Advisory) (first, second string) {
	line := strings.TrimSpace(adv.Summary)
	if _, rest, ok := strings.Cut(adv.Details, "has been resolved:"); ok && !strings.Contains(line, ":") {
		line = strings.TrimSpace(rest)
	}
	line, _, _ = strings.Cut(line, "\n")
	word := func() string {
		w, rest, ok := strings.Cut(line, ":")
		if !ok {
			return ""
		}
		line = rest
		w, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(w)), ",")
		if strings.ContainsAny(w, " \t(\"'") {
			return ""
		}
		return w
	}
	if first = word(); first != "" {
		second = word()
	}
	return first, second
}

func (f *firstParty) subsystem(adv Advisory) subsystem {
	first, second := subjectWords(adv)
	s := subsystem{prefix: first}
	if first == "" || strings.Contains(first, "..") {
		return s
	}
	x := f.index()
	top, _, nested := strings.Cut(first, "/")
	s.dirs = subsysDirs(first + "/" + second)
	if s.dirs == nil && (first == "net" || first == "fs" || first == "kernel") {
		s.dirs = subsysDirs(second)
	}
	if s.dirs == nil {
		s.dirs = subsysDirs(first)
	}
	if s.dirs == nil && nested {
		switch {
		case x.prodDirs[first] || f.kc.dirExists(first):
			s.dirs = []string{first}
		case top == "mm" || top == "kernel" || top == "lib":
			s.dirs = []string{top}
		case top == "fs" || top == "net" || top == "drivers" || top == "arch" || top == "sound" || top == "security":
			s.dirs = []string{first}
		default:
			s.dirs = subsysDirs(top)
		}
	}
	if at := slices.IndexFunc(s.dirs, func(d string) bool { return x.prodDirs[d] }); at >= 0 {
		s.dir = s.dirs[at]
	}
	return s
}

// firstPartyMatch is the code an advisory is about, as far as the index and
// the clone show it.
type firstPartyMatch struct {
	targets  []codeTarget
	outside  []string // source files it names that the index does not hold
	sub      subsystem
	narrowed bool   // targets outside the subject's directory were set aside
	fallback bool   // targets are a whole subsystem
	note     string // why there are no targets
}

// match resolves adv to code: the symbols it lists and the files its local
// fix changes, then the files, the subsystem and the functions its text names.
func (f *firstParty) match(adv Advisory, own []Affected) firstPartyMatch {
	x := f.index()
	m := firstPartyMatch{sub: f.subsystem(adv)}
	if m.targets, m.outside = f.anchored(adv, own); len(m.targets) > 0 {
		return m
	}
	text := adv.Summary + "\n" + adv.Details
	var refs []string
	if len(m.outside) == 0 {
		refs, m.outside = x.referencedFiles(text)
	}
	if len(refs) == 0 && len(m.outside) > 0 {
		named := m.outside[:min(len(m.outside), maxNamedSources)]
		m.note = "Advisory references source file(s) outside indexed Prod units: " + strings.Join(named, ", ") + "."
		return m
	}
	m.outside = nil
	if len(refs) == 0 && len(m.sub.dirs) > 0 && m.sub.dir == "" {
		m.note = "Advisory subsystem " + m.sub.prefix + " (" + strings.Join(m.sub.dirs, ", ") + ") is outside indexed Prod units."
		return m
	}
	m.targets, m.narrowed = x.proseSymbols(text, refs, m.sub)
	switch {
	case len(m.targets) > 0:
	case len(refs) > 0:
		m.targets = filesAsTargets(refs)
	case m.sub.dir != "":
		m.targets, m.fallback = filesAsTargets(x.filesUnder(m.sub.dir)), true
	default:
		m.note = "Checkout is in the vulnerable range; the advisory names no function, file or subsystem the index holds."
	}
	return m
}

// anchored is the symbols adv lists and the code its fixes change, and the
// source files of a fix the index does not hold. Where no fix is in the
// clone, the commits that introduced the flaw stand in.
func (f *firstParty) anchored(adv Advisory, own []Affected) (targets []codeTarget, outside []string) {
	x := f.index()
	add := func(ts ...codeTarget) {
		for _, t := range ts {
			if !slices.Contains(targets, t) {
				targets = append(targets, t)
			}
		}
	}
	for _, s := range collectAdvisorySymbols(adv) {
		name := s[strings.LastIndexAny(s, ".:")+1:]
		add(x.funcs[name]...)
		add(x.vars[name]...)
	}
	ranges := f.ownGitRanges(own)
	fixes := func(ev Event) string { return ev.Fixed }
	intros := func(ev Event) string { return ev.Introduced }
	for pass, pick := range [...]func(Event) string{fixes, intros} {
		if pass == 1 && (len(targets) > 0 || len(outside) > 0) {
			break
		}
		for _, r := range ranges {
			for _, ev := range r.Events {
				for _, c := range f.history().changedInCommit(pick(ev)) {
					if x.prod[c.path] {
						add(x.changedTargets(c)...)
					} else if pass == 0 && !x.nonProd[c.path] && isCSourcePath(c.path) && !slices.Contains(outside, c.path) {
						outside = append(outside, c.path)
					}
				}
			}
		}
	}
	return targets, outside
}

// changedTargets is the declared functions a commit changed in one Prod file,
// or the file where it changed none the index has.
func (x *firstPartyIndex) changedTargets(c gitChange) []codeTarget {
	var out []codeTarget
	for _, name := range c.funcs {
		for _, t := range x.lookup(name, false) {
			if t.file == c.path {
				out = append(out, t)
			}
		}
	}
	if len(out) == 0 {
		return []codeTarget{{file: c.path}}
	}
	return out
}

// lookup is the declared functions name may be, and with vars the variables:
// a system call is declared under the names its macro makes.
func (x *firstPartyIndex) lookup(name string, vars bool) []codeTarget {
	if out := x.funcs[name]; len(out) > 0 {
		return out
	}
	call := name
	for _, arch := range [...]string{"__x64_", "__ia32_", "__arm64_", "__se_", "__do_"} {
		call = strings.TrimPrefix(call, arch)
	}
	if base, ok := strings.CutPrefix(call, "sys_"); ok {
		for _, as := range [...]string{"sys_", "__se_sys_", "__do_sys_", "ksys_", "do_sys_"} {
			if out := x.funcs[as+base]; len(out) > 0 {
				return out
			}
		}
	}
	if vars {
		return x.vars[name]
	}
	return nil
}

// referencedFiles is the source paths text names: the Prod files they are,
// and those the index holds in no stratum. The files every crash report's
// trace runs through are left out.
func (x *firstPartyIndex) referencedFiles(text string) (prod, outside []string) {
	toks := strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./+-", r))
	})
	for _, tok := range toks {
		tok = strings.TrimRight(tok, ".")
		if !strings.Contains(tok, "/") || !isCSourcePath(tok) {
			continue
		}
		rel, held := x.resolvePath(tok)
		switch {
		case !strings.Contains(rel, "/") || isTraceFile(rel):
		case held && x.prod[rel]:
			if !slices.Contains(prod, rel) {
				prod = append(prod, rel)
			}
		case !held && !slices.Contains(outside, rel):
			outside = append(outside, rel)
		}
	}
	return prod, outside
}

// resolvePath is the indexed file tok names: the path itself, less a diff's
// a/ or b/, below a build's absolute directory, or the one Prod file it is
// the end of.
func (x *firstPartyIndex) resolvePath(tok string) (rel string, held bool) {
	has := func(p string) bool { return x.prod[p] || x.nonProd[p] }
	if has(tok) {
		return tok, true
	}
	if strings.HasPrefix(tok, "/") {
		for rest := strings.TrimLeft(tok, "/"); strings.Contains(rest, "/"); {
			if has(rest) {
				return rest, true
			}
			dir, below, _ := strings.Cut(rest, "/")
			if dir == "drivers" || dir == "arch" || dir == "sound" || dir == "tools" || dir == "samples" {
				return rest, false
			}
			rest = below
		}
		return strings.TrimLeft(tok, "/"), false
	}
	for strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") {
		_, tok, _ = strings.Cut(tok, "/")
	}
	if strings.HasPrefix(tok, "a/") || strings.HasPrefix(tok, "b/") {
		tok = tok[2:]
	}
	if has(tok) {
		return tok, true
	}
	found := ""
	for _, p := range x.byTail[path.Join(path.Base(path.Dir(tok)), path.Base(tok))] {
		if strings.HasSuffix(p, "/"+tok) {
			if found != "" {
				return tok, false
			}
			found = p
		}
	}
	if found != "" {
		return found, true
	}
	return tok, false
}

func isTraceFile(rel string) bool {
	for _, p := range [...]string{"mm/kasan/", "mm/kmsan/", "mm/kfence/", "kernel/kcsan/", "lib/dump_stack.", "lib/ubsan.", "arch/x86/entry/", "arch/x86/kernel/dumpstack"} {
		if strings.HasPrefix(rel, p) {
			return true
		}
	}
	return false
}

// proseSymbols is the declared symbols text names: those it writes as a call
// or a trace frame, or else as a word with an underscore. narrowed is that
// some lay outside the subject's directory and were set aside for those in it.
func (x *firstPartyIndex) proseSymbols(text string, refs []string, sub subsystem) (out []codeTarget, narrowed bool) {
	var called, words []string
	scanIdents(text, func(name string, call bool) {
		switch {
		case call && !slices.Contains(called, name):
			called = append(called, name)
		case !call && len(name) >= 5 && strings.Contains(name, "_") && !slices.Contains(words, name):
			words = append(words, name)
		}
	})
	if out = x.pick(called, false, refs, sub); len(out) == 0 {
		out = x.pick(words, true, refs, sub)
	}
	if sub.dir == "" {
		return out, false
	}
	var inside []codeTarget
	for _, t := range out {
		if underDir(t.file, sub.dir) {
			inside = append(inside, t)
		}
	}
	if len(inside) == 0 || len(inside) == len(out) {
		return out, false
	}
	return inside, true
}

// pick is the declarations of names, each scoped to the files refs, then to
// the subject's directory. A primitive the whole kernel calls counts only
// where the advisory is about its own home, and only with nothing better.
func (x *firstPartyIndex) pick(names []string, vars bool, refs []string, sub subsystem) []codeTarget {
	var specific, common []codeTarget
	for _, name := range names {
		if isIgnoredProseSymbol(name) {
			continue
		}
		all := x.lookup(name, vars)
		inRefs := declaredIn(all, func(file string) bool { return slices.Contains(refs, file) })
		if home := primitiveHome(name); home != "" {
			if len(inRefs) > 0 {
				common = append(common, inRefs...)
			} else if sub.dir != "" && underDir(sub.dir, home) {
				common = append(common, all...)
			}
			continue
		}
		if len(inRefs) == 0 && sub.dir != "" {
			inRefs = declaredIn(all, func(file string) bool { return underDir(file, sub.dir) })
		}
		if len(inRefs) > 0 {
			all = inRefs
		}
		specific = append(specific, all...)
	}
	if len(specific) > 0 {
		return specific
	}
	return common
}

func declaredIn(all []codeTarget, keep func(string) bool) (out []codeTarget) {
	for _, t := range all {
		if keep(t.file) {
			out = append(out, t)
		}
	}
	return out
}
