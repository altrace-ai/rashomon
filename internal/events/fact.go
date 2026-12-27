package events

import (
	"crypto/sha256"
	"encoding/hex"
)

// FactKind is the closed vocabulary of a durable fact's kind (C1): the
// second segment of its FactID.
type FactKind string

// The fact kinds: a landed mutation of a project file, a gate run, a rule
// hit, a conflict, a directive and an obligation.
const (
	FactMutation   FactKind = "mut"
	FactGateRun    FactKind = "gate"
	FactRuleHit    FactKind = "rule"
	FactConflict   FactKind = "conf"
	FactDirective  FactKind = "dir"
	FactObligation FactKind = "obl"
)

// FactID names one fact across every consumer: "fact:<kind>:<24 hex>", the
// hex the first 12 bytes of an HMAC-SHA256 under the install key (NewFactID),
// so no path, word or content is readable from it.
type FactID string

// factDomain leads every FactID's message, so no message the install key
// signs elsewhere can equal a fact's.
const factDomain = "\x00rashomon-fact-v2\x00"

// factHexLen is the hex length of a FactID's digest segment: 12 bytes.
const factHexLen = 24

// NewFactID is the FactID of kind over parts under installKey: the HMAC of
// factDomain, kind and the parts each led by a NUL byte. The two hashes of
// the HMAC (RFC 2104) are each taken of one buffer, of 256 bytes on the
// stack, so an id costs its own string alone, and a message too long for the
// buffer a copy on the heap; crypto/hmac's states cost eight allocations an
// id. Equal inputs give equal IDs under one install.
func NewFactID(installKey []byte, kind FactKind, parts ...string) FactID {
	var pad [sha256.BlockSize]byte
	if len(installKey) > len(pad) {
		short := sha256.Sum256(installKey)
		copy(pad[:], short[:])
	} else {
		copy(pad[:], installKey)
	}
	const inner, outer = 0x36, 0x5c
	for i := range pad {
		pad[i] ^= inner
	}
	var buf [256]byte
	b := append(buf[:0], pad[:]...)
	b = append(b, factDomain...)
	b = append(b, kind...)
	for _, p := range parts {
		b = append(b, 0)
		b = append(b, p...)
	}
	sum := sha256.Sum256(b)
	for i := range pad {
		pad[i] ^= inner ^ outer
	}
	sum = sha256.Sum256(append(append(buf[:0], pad[:]...), sum[:]...))
	var out [len("fact:") + len(FactObligation) + 1 + factHexLen + 2]byte
	o := append(out[:0], "fact:"...)
	o = append(o, kind...)
	o = append(o, ':')
	o = hex.AppendEncode(o, sum[:factHexLen/2])
	return FactID(o)
}

// ActorKind says who made a landed mutation.
type ActorKind string

// The actors: the main agent, a subagent (its AgentID set), and a change
// no hooked call made.
const (
	ActorMain     ActorKind = "main"
	ActorSubagent ActorKind = "subagent"
	ActorExternal ActorKind = "external"
)

// Actor is who made a landed mutation.
type Actor struct {
	Kind      ActorKind `json:"kind"`
	AgentID   string    `json:"agent_id,omitempty"`
	AgentType string    `json:"agent_type,omitempty"`
}

// LandedMutation is one project file a hooked call created, modified or
// deleted, as its post saw it land (C1): the one in-memory event every
// consumer of a landed write reads (hook.Post.LandedMutations). Op and
// Source take the store's closed words (store.MutCreate, store.MutSourceTool
// and the rest); ContentSHA256 is empty on a delete, a file over 1 MiB and a
// file that is not regular. ScopeV5 is whether the call's record scope keeps
// paths: below it the record keeps none of these (store.GateExecution).
type LandedMutation struct {
	FactID        FactID `json:"fact_id"`
	SessionID     string `json:"session_id"`
	PromptID      string `json:"prompt_id,omitempty"`
	ToolUseID     string `json:"tool_use_id"`
	ToolName      string `json:"tool_name"`
	DeclSeq       int64  `json:"decl_seq"`
	LandedSeq     int64  `json:"landed_seq"`
	Actor         Actor  `json:"actor"`
	ProjectRoot   string `json:"project_root"`
	RelPath       string `json:"rel_path"`
	CWD           string `json:"cwd"`
	Op            string `json:"op"`
	Source        string `json:"source"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	ScopeV5       bool   `json:"scope_v5"`
}
