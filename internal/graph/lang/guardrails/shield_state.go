package guardrails

import (
	"encoding/json"
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// The files a state is kept in, in the directory the tool works in: the
// second is the backend the directory was initialised with, and holds the
// state itself only where there is no remote one.
const (
	localState   = "terraform.tfstate"
	backendState = ".terraform/terraform.tfstate"
)

// stateFile is what is read of one state: never a resource or an output,
// either of which can hold a secret.
type stateFile struct {
	lineage string
	serial  int64
	ok      bool
}

// StackState is what the state beside a command says of how far it reaches,
// as the end of a sentence, "" where nothing is known. read reads a file by
// its path in the directory the tool works in; pushed is the state file the
// command would push over the stored one, "" for none.
//
// A push is held against the local state by the two marks the tool itself
// checks and -force passes over: the lineage, one state's identity for life,
// and the serial, which rises with every write.
func StackState(read func(string) ([]byte, bool), pushed string) string {
	local := readState(read, localState)
	if pushed != "" && local.ok {
		if p := readState(read, pushed); p.ok {
			switch {
			case p.lineage != local.lineage:
				return "the lineage of the pushed file is not that of the local state"
			case p.serial < local.serial:
				return "the pushed file is at serial " + strconv.FormatInt(p.serial, 10) +
					", behind the local state at " + strconv.FormatInt(local.serial, 10)
			}
		}
	}
	if kind := backendType(read); kind != "" && kind != "local" {
		return "its state is in a shared " + kind + " backend"
	}
	if local.ok {
		return "its local state is at serial " + strconv.FormatInt(local.serial, 10)
	}
	return ""
}

// readState is a state's lineage and serial, not ok for a file that is missing,
// is not JSON or states no lineage.
func readState(read func(string) ([]byte, bool), name string) stateFile {
	b, ok := read(name)
	if !ok || !json.Valid(b) { // jsonscan reads only what has passed Valid
		return stateFile{}
	}
	root := jsonscan.ValueSpan(b)
	lineage, err := jsonscan.Lookup(b, root, "lineage")
	if err != nil || lineage.Kind != jsonscan.String {
		return stateFile{}
	}
	serial, err := jsonscan.Lookup(b, root, "serial")
	if err != nil {
		return stateFile{}
	}
	n, err := strconv.ParseInt(string(serial.Raw(b)), 10, 64)
	if err != nil {
		return stateFile{}
	}
	id, err := jsonscan.DecodeString(b, lineage)
	return stateFile{lineage: id, serial: n, ok: err == nil && id != ""}
}

// backendType is the kind of backend the directory was initialised with, "s3"
// or "gcs". The settings beside it can hold a credential and are not read.
func backendType(read func(string) ([]byte, bool)) string {
	b, ok := read(backendState)
	if !ok || !json.Valid(b) {
		return ""
	}
	backend, err := jsonscan.Lookup(b, jsonscan.ValueSpan(b), "backend")
	if err != nil || backend.Kind != jsonscan.Object {
		return ""
	}
	kind, err := jsonscan.Lookup(b, backend, "type")
	if err != nil || kind.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(b, kind)
	if err != nil || len(s) > 16 {
		return ""
	}
	for i := range len(s) {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return s
}
