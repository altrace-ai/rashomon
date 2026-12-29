package vulnreach

import "strings"

// scanIdents calls fn with each C identifier of text, less a compiler's
// suffix, and whether it is written as a call, name(), or a trace frame,
// name+0x1f. A file's own name is no identifier.
func scanIdents(text string, fn func(name string, call bool)) {
	for i := 0; i < len(text); {
		if !isIdentByte(text[i]) {
			i++
			continue
		}
		start := i
		for i < len(text) && isIdentByte(text[i]) {
			i++
		}
		name := text[start:i]
		if name[0] >= '0' && name[0] <= '9' {
			continue
		}
		end, cloned := i, false
		for end < len(text) && text[end] == '.' {
			next := end + 1
			for next < len(text) && isIdentByte(text[next]) {
				next++
			}
			part := text[end+1 : next]
			digits := part != "" && strings.Trim(part, "0123456789") == ""
			if part != "cold" && part != "isra" && part != "part" && part != "constprop" && !(cloned && digits) {
				break
			}
			end, cloned = next, true
		}
		rest := text[end:]
		if !cloned && len(rest) > 1 && rest[0] == '.' && (rest[1] == 'c' || rest[1] == 'h') && (len(rest) == 2 || !isIdentByte(rest[2])) {
			continue
		}
		i = end
		fn(name, strings.HasPrefix(rest, "()") || strings.HasPrefix(rest, "+0x"))
	}
}

// isIgnoredProseSymbol is whether name is a macro, or a word of C, POSIX or
// English more often than it is one function.
func isIgnoredProseSymbol(name string) bool {
	if len(name) < 4 || name == strings.ToUpper(name) {
		return true
	}
	switch name {
	case "main", "init", "exit", "open", "close", "read", "write", "free", "poll", "bind", "listen", "accept", "connect",
		"send", "recv", "stat", "mmap", "ioctl", "fork", "clone", "kill", "wait", "sync", "lock", "unlock", "next", "prev",
		"find", "test", "show", "list", "sort", "copy", "move":
		return true
	}
	return false
}

// primitiveHome is the directory a kernel-wide allocator, lock or logging
// primitive, or a function of every trace, is about; "" for any other name.
func primitiveHome(name string) string {
	switch name {
	case "kfree", "kmalloc", "kzalloc", "kcalloc", "krealloc", "kvfree", "kvmalloc", "kvzalloc", "vfree", "vmalloc", "vzalloc",
		"folio_put", "folio_get", "put_page", "get_page":
		return "mm"
	case "kfree_skb", "consume_skb", "dev_kfree_skb", "sock_put", "sock_hold":
		return "net/core"
	case "mutex_lock", "mutex_unlock", "spin_lock", "spin_unlock", "spin_lock_bh", "spin_unlock_bh", "spin_lock_irq",
		"spin_unlock_irq", "spin_lock_irqsave", "spin_unlock_irqrestore":
		return "kernel/locking"
	case "rcu_read_lock", "rcu_read_unlock", "synchronize_rcu", "call_rcu":
		return "kernel/rcu"
	case "schedule":
		return "kernel/sched"
	case "schedule_work", "flush_work", "cancel_work_sync", "kthread", "worker_thread", "process_one_work",
		"process_scheduled_works", "ret_from_fork", "ret_from_fork_asm", "__warn":
		return "kernel"
	case "printk", "_printk":
		return "kernel/printk"
	case "kasan_report", "print_report", "print_address_description", "kasan_save_stack", "kasan_save_track":
		return "mm/kasan"
	case "memcpy", "memset", "memmove", "memcmp", "strlen", "strcmp", "strncmp", "snprintf", "dump_stack", "dump_stack_lvl":
		return "lib"
	case "do_syscall_64", "do_syscall_x64", "entry_SYSCALL_64_after_hwframe", "report_bug", "handle_bug", "show_stack":
		return "arch"
	}
	return ""
}
