package wrap

import (
	"slices"
	"testing"
)

// shortFlags answers as the map it replaced did (RES-2): each program its
// flags in order, and none for a word that is no program of it.
func TestInitStatic_ShortFlags(t *testing.T) {
	password := []shortFlag{{"-p", 0}}
	old := map[string][]shortFlag{
		"curl":       {{"-u", ':'}, {"--user", ':'}, {"-U", ':'}, {"--proxy-user", ':'}},
		"mysql":      password,
		"mysqldump":  password,
		"mysqladmin": password,
		"mariadb":    password,
		"sshpass":    password,
		"redis-cli":  {{"-a", 0}, {"--pass", 0}},
	}
	for prog, want := range old {
		if got := shortFlags(prog); !slices.Equal(got, want) {
			t.Errorf("shortFlags(%q) = %v, want %v", prog, got, want)
		}
		for _, near := range []string{prog + "x", prog[1:], " " + prog} {
			if _, is := old[near]; !is && shortFlags(near) != nil {
				t.Errorf("shortFlags(%q) = %v, want none", near, shortFlags(near))
			}
		}
	}
	for _, none := range []string{"", ".", "ssh", "redis"} {
		if got := shortFlags(none); got != nil {
			t.Errorf("shortFlags(%q) = %v, want none", none, got)
		}
	}
}
