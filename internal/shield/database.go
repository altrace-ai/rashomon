package shield

import (
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// The two variables a migration tool reads its connections from: the database
// itself, and the scratch one it empties at will.
const (
	databaseVar = "DATABASE_URL"
	shadowVar   = "SHADOW_DATABASE_URL"
)

// envFiles are the dotenv files a tool loads with no flag naming another. A
// production or a staging file is not among them: it holds a remote host as a
// matter of course, and no tool reads it unasked. One the line names is read
// in place of all of these (envNamed).
var envFiles = [...]string{".env", ".env.local", ".env.development", ".env.development.local"}

// maxEnvNamed bounds the dotenv files read of those a line names.
const maxEnvNamed = 4

// databaseReach is why a reset reaches further than a scratch database on this
// machine, false where it does not or nothing states the connection.
//
// What the command line states wins over a file, as it does for the tools. A
// file is named in the finding, and never the host or any other part of what
// it holds.
func databaseReach(r lang.ShieldRuling, line, dir, root string, read Reader) (string, bool) {
	const elsewhere = " a host other than localhost"
	if r.Host != "" && !strings.Contains(r.Host, "$") {
		return "the command line names" + elsewhere, !localHost(r.Host)
	}
	if remote, stated := remoteURL(r.URL); stated {
		return "the command line names" + elsewhere, remote
	}
	if all := assignedAll(line, databaseVar); len(all) > 0 {
		for _, url := range all {
			if remote, stated := remoteURL(url); stated && remote {
				return "the command line names" + elsewhere, true
			}
		}
		return "the command line names" + elsewhere, false
	}
	for _, file := range envPaths(r, line, dir, root) {
		b, ok := read(file)
		if !ok {
			continue
		}
		main, shadow := envValue(string(b), databaseVar), envValue(string(b), shadowVar)
		name := filepath.Base(file)
		if remote, _ := remoteURL(main); remote {
			return databaseVar + " in " + name + " names" + elsewhere, true
		}
		if main != "" && main == shadow {
			return shadowVar + " equals " + databaseVar + " in " + name, true
		}
	}
	return "", false
}

// envPaths are the dotenv files the command reads: those its line names, else
// the default ones of its own directory, of the ones its tool adds, and of the
// project's root.
func envPaths(r lang.ShieldRuling, line, dir, root string) []string {
	if named := envNamed(line); len(named) > 0 {
		for i, n := range named {
			named[i] = under(dir, n)
		}
		return named
	}
	dirs := []string{dir}
	for _, d := range r.EnvDirs {
		dirs = append(dirs, under(dir, d))
	}
	if root != "" && root != dir {
		dirs = append(dirs, root)
	}
	out := make([]string, 0, len(dirs)*len(envFiles))
	for _, d := range dirs {
		for _, f := range envFiles {
			out = append(out, filepath.Join(d, f))
		}
	}
	return out
}

// envNamed is the dotenv files a line names, as in `dotenv -e .env.production
// --` and `source .env.prod`.
func envNamed(line string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" \t\n\"'=;&|()<>", r) }) {
		if base := filepath.Base(w); (base == ".env" || strings.HasPrefix(base, ".env.")) && len(out) < maxEnvNamed {
			out = append(out, w)
		}
	}
	return out
}

// assignedAll returns every value line assigns to name in front of a command,
// so a later remote assignment cannot be hidden behind an earlier localhost one.
func assignedAll(line, name string) []string {
	var out []string
	for from := 0; ; {
		i := strings.Index(line[from:], name+"=")
		if i < 0 {
			return out
		}
		i += from
		from = i + len(name) + 1
		if i > 0 && nameByte(line[i-1]) {
			continue // the end of a longer name, SHADOW_DATABASE_URL's
		}
		v := line[from:]
		if v != "" && (v[0] == '"' || v[0] == '\'') {
			q := v[:1]
			val, _, ok := strings.Cut(v[1:], q)
			out = append(out, val)
			if ok {
				from += len(val) + 2
			} else {
				return out
			}
			continue
		}
		if end := strings.IndexAny(v, " \t\n;&|"); end >= 0 {
			v = v[:end]
		}
		out = append(out, v)
		from += len(v)
	}
}

func nameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// envValue is the value a dotenv file gives name, its last, "" for none.
func envValue(body, name string) string {
	value := ""
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		rest, ok := strings.CutPrefix(line, name)
		if !ok {
			continue
		}
		if rest, ok = strings.CutPrefix(strings.TrimSpace(rest), "="); !ok {
			continue
		}
		v := strings.TrimSpace(rest)
		if v != "" && strings.IndexByte("\"'`", v[0]) >= 0 {
			v, _, _ = strings.Cut(v[1:], v[:1])
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		value = v
	}
	return value
}

// remoteURL reports a connection string that names a host other than this
// machine. stated is false for one that does not say: no URL at all, or one
// the shell or another variable completes.
func remoteURL(url string) (remote, stated bool) {
	if strings.Contains(url, "${") {
		return false, false
	}
	lower := strings.ToLower(url)
	isSQLServer := strings.HasPrefix(lower, "jdbc:sqlserver:")
	isOracle := strings.HasPrefix(lower, "jdbc:oracle:")
	_, rest, ok := strings.Cut(url, "://")
	if !ok {
		if !strings.HasPrefix(lower, "jdbc:") {
			return false, false
		}
		at := strings.LastIndexByte(url, '@')
		if at < 0 {
			return false, false
		}
		rest = strings.TrimPrefix(url[at+1:], "//")
	}
	if strings.HasPrefix(rest, "$") {
		return false, false
	}
	authority := rest
	if isSQLServer {
		if i := strings.IndexAny(authority, "/?#;"); i >= 0 {
			authority = authority[:i]
		}
	} else {
		if i := strings.IndexAny(authority, "/?#"); i >= 0 {
			authority = authority[:i]
		}
		if i := strings.LastIndexByte(authority, '@'); i >= 0 {
			authority = authority[i+1:]
		}
		if i := strings.IndexByte(authority, ';'); i >= 0 {
			authority = authority[:i]
		}
	}
	if authority == "" {
		// A socket, unless the query names the host after all.
		_, host, ok := strings.Cut(rest, "host=")
		if !ok {
			return false, true
		}
		host, _, _ = strings.Cut(host, "&")
		return !localHost(host), true
	}
	for host := range strings.SplitSeq(authority, ",") {
		if isOracle && !strings.HasPrefix(host, "[") && strings.Count(host, ":") >= 2 {
			host, _, _ = strings.Cut(host, ":")
		}
		if !localHost(host) {
			return true, true
		}
	}
	return false, true
}

// localHost reports a host, with or without a port, that is this machine.
func localHost(host string) bool {
	host = strings.ToLower(host)
	if strings.HasPrefix(host, "[") {
		host, _, _ = strings.Cut(host[1:], "]")
	} else if strings.Count(host, ":") == 1 {
		host, _, _ = strings.Cut(host, ":")
	}
	switch host {
	case "", "localhost", "::1", "0.0.0.0", "host.docker.internal":
		return true
	}
	return strings.HasPrefix(host, "/") || strings.HasPrefix(host, "%2f") || // a socket's directory
		strings.HasSuffix(host, ".localhost") || loopback(host)
}

// loopback reports a dotted address of 127.0.0.0/8, not a name that starts
// like one.
func loopback(host string) bool {
	rest, ok := strings.CutPrefix(host, "127.")
	return ok && strings.Trim(rest, "0123456789.") == ""
}
