package install

import "errors"

// ErrWindowsUnsupported reports that hook registration was refused on native
// Windows because shellQuote emits POSIX single-quoted commands that cmd.exe
// cannot execute.
var ErrWindowsUnsupported = errors.New(
	"install: native Windows hook registration is not supported because POSIX single-quoted hook commands fail under cmd.exe; " +
		"run `rashomon watch` inside WSL2 for recorded hooks, or use read-only `rashomon xray` on native Windows",
)

// RefuseWindowsOS rejects hook installation when running natively on Windows.
// It takes goos as an argument so tests on POSIX hosts can verify the guard, and
// is shared by both install.Apply and hookset.Set.Apply.
func RefuseWindowsOS(goos string) error {
	return refuseWindowsOS(goos)
}

func refuseWindowsOS(goos string) error {
	if goos == "windows" {
		return ErrWindowsUnsupported
	}
	return nil
}
