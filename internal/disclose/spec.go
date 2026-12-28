package disclose

import "github.com/altrace-ai/rashomon/v2/internal/spec"

// specFiles is the inventory's rows for the trust bindings `rashomon spec
// trust` writes (card SPEC-TRUST1), the key they are signed under (D173),
// and each one's replacement. Like learnFiles, they sit apart from
// defaultFiles for Law 10.
func specFiles() []FileRule {
	return []FileRule{
		{
			Base:       "",
			Pattern:    spec.TrustFile,
			Mode:       "0600",
			Purpose:    "the repository specs a person trusted at a terminal, so what each declares counts; an edited file matches none",
			Holds:      "per trusted spec: its project's directory and its path in the clear, its digest, and when it was trusted; an HMAC over them under spec-trust.key",
			NeverHolds: "a spec's contents, or anything about a call",
			RemovedBy:  "`rashomon spec untrust`; purge",
			Owner:      "spec",
		},
		{
			Base:       "",
			Pattern:    "." + spec.TrustFile + ".tmp-*",
			Mode:       "0600",
			Purpose:    "spec-trust.json's replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what spec-trust.json is about to hold",
			NeverHolds: "a spec's contents, or anything about a call",
			RemovedBy:  "the write that made it (renamed over spec-trust.json); purge",
			Owner:      "spec",
		},
		{
			Base:       "",
			Pattern:    spec.TrustKeyFile,
			Mode:       "0600",
			Purpose:    "the key spec-trust.json and knowledge-trust.json are signed with, written with the first trust, so a trust file that does not carry a MAC under this key trusts nothing",
			Holds:      "32 random bytes",
			NeverHolds: "anything about a spec, a call or a session",
			RemovedBy:  "purge",
			Owner:      "spec",
		},
		{
			Base:       "",
			Pattern:    "." + spec.TrustKeyFile + ".tmp-*",
			Mode:       "0600",
			Purpose:    "spec-trust.key's replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what spec-trust.key is about to hold",
			NeverHolds: "anything about a spec, a call or a session",
			RemovedBy:  "the write that made it (renamed over spec-trust.key); purge",
			Owner:      "spec",
		},
		{
			Base:       spec.DirRules,
			Pattern:    "*/" + spec.LocalSpecFile,
			Mode:       "0600",
			Purpose:    "one project's personal or imported team-pack spec rules, read beside the repository's spec once trusted in spec-trust.json",
			Holds:      "declared gates and rules promoted or imported for this project, with each rule's origin metadata",
			NeverHolds: "file contents, prompts, command text or anything about a session",
			RemovedBy:  "purge",
			Owner:      "spec",
		},
		{
			Base:       spec.DirRules,
			Pattern:    "*/." + spec.LocalSpecFile + ".tmp-*",
			Mode:       "0600",
			Purpose:    "a project's spec.local.json replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what spec.local.json is about to hold",
			NeverHolds: "file contents, prompts, command text or anything about a session",
			RemovedBy:  "the write that made it (renamed over spec.local.json); purge",
			Owner:      "spec",
		},
	}
}
