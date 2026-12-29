package render

// Causal contract-delta and pretool-fence templates (Causal Notes V3):
// single-line, STR-14 statements of fact rendered under pattern.DeclaredFact.

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// ContractDeltaSigBinding reports an arity-breaking signature change with one
// unedited caller site and argument mismatch counts.
type ContractDeltaSigBinding struct {
	Symbol  slot.Ident    `slot:"symbol"`
	Was     slot.SigDelta `slot:"was"`
	Now     slot.SigDelta `slot:"now"`
	Site1   slot.Site     `slot:"site1"`
	Caller1 slot.Ident    `slot:"caller1"`
	Got1    slot.Count    `slot:"got1"`
	Want1   slot.Count    `slot:"want1"`
	More    slot.Count    `slot:"more"`
	Edited  slot.Count    `slot:"edited"`
	Total   slot.Count    `slot:"total"`
}

// ContractDeltaSigTwoBinding reports an arity-breaking signature change with
// two unedited caller sites and argument mismatch counts.
type ContractDeltaSigTwoBinding struct {
	Symbol  slot.Ident    `slot:"symbol"`
	Was     slot.SigDelta `slot:"was"`
	Now     slot.SigDelta `slot:"now"`
	Site1   slot.Site     `slot:"site1"`
	Caller1 slot.Ident    `slot:"caller1"`
	Got1    slot.Count    `slot:"got1"`
	Want1   slot.Count    `slot:"want1"`
	Site2   slot.Site     `slot:"site2"`
	Caller2 slot.Ident    `slot:"caller2"`
	Got2    slot.Count    `slot:"got2"`
	Want2   slot.Count    `slot:"want2"`
	More    slot.Count    `slot:"more"`
	Edited  slot.Count    `slot:"edited"`
	Total   slot.Count    `slot:"total"`
}

// ContractDeltaCallersBinding reports a type/return or arity-unknown signature
// change with the list of caller sites in the repository graph.
type ContractDeltaCallersBinding struct {
	Symbol slot.Ident    `slot:"symbol"`
	Was    slot.SigDelta `slot:"was"`
	Now    slot.SigDelta `slot:"now"`
	Sites  slot.SiteList `slot:"sites"`
}

// ContractDeltaRemovedBinding reports removal of an exported symbol with callers.
type ContractDeltaRemovedBinding struct {
	Symbol slot.Ident    `slot:"symbol"`
	Was    slot.SigDelta `slot:"was"`
	Sites  slot.SiteList `slot:"sites"`
}

// ContractDeltaCollabBinding reports a body-level mutation whose symbol has a
// cross-file or intra-unit collaborator.
type ContractDeltaCollabBinding struct {
	Symbol slot.Ident    `slot:"symbol"`
	Peer   slot.Ident    `slot:"peer"`
	Site   slot.Site     `slot:"site"`
	Sig    slot.SigDelta `slot:"sig"`
}

// ContractDeltaWireBinding reports a modified or removed route/topic contract.
type ContractDeltaWireBinding struct {
	Route slot.Approved `slot:"route"`
	Delta slot.SigDelta `slot:"delta"`
	Sites slot.SiteList `slot:"sites"`
}

// ContractDeltaTableBinding reports a modified SQL table write or migration.
type ContractDeltaTableBinding struct {
	Column slot.Ident    `slot:"column"`
	Table  slot.Ident    `slot:"table"`
	Delta  slot.SigDelta `slot:"delta"`
	Sites  slot.SiteList `slot:"sites"`
}

// ContractDeltaRecordBinding is the v4 path-free and name-free steer record form.
type ContractDeltaRecordBinding struct {
	Listed slot.Count `slot:"listed"`
	More   slot.Count `slot:"more"`
	Edited slot.Count `slot:"edited"`
}

// PretoolFenceBinding renders a PreToolUse Chesterton-fence or declared_fact advisory.
type PretoolFenceBinding struct {
	Path   slot.Path     `slot:"path"`
	Rule   slot.RuleID   `slot:"rule"`
	Clause slot.Approved `slot:"clause"`
}

// PretoolFenceRecordBinding is the v4 path-free pretool-fence steer record form.
type PretoolFenceRecordBinding struct {
	Rule  slot.RuleID `slot:"rule"`
	Count slot.Count  `slot:"count"`
}

func templatesContractDelta() map[templateKey]template {
	return map[templateKey]template{
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaSigBinding{})}: {
			id:     "contract-delta-sig/v1",
			format: "rashomon record: this edit changed {symbol} from {was} to {now}; caller {site1} ({caller1}) passes {got1} of {want1} arguments; {more} more callers in the graph ({edited} of {total} edited in this session).",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaSigTwoBinding{})}: {
			id:     "contract-delta-sig-two/v1",
			format: "rashomon record: this edit changed {symbol} from {was} to {now}; caller {site1} ({caller1}) passes {got1} of {want1} arguments; caller {site2} ({caller2}) passes {got2} of {want2} arguments; {more} more callers in the graph ({edited} of {total} edited in this session).",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaCallersBinding{})}: {
			id:     "contract-delta-callers/v1",
			format: "rashomon record: this edit changed {symbol} from {was} to {now}; unedited callers in the graph: {sites}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaRemovedBinding{})}: {
			id:     "contract-delta-removed/v1",
			format: "rashomon record: this edit removed {symbol} ({was}); callers in the graph: {sites}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaCollabBinding{})}: {
			id:     "contract-delta-collab/v1",
			format: "rashomon record: this edit in {symbol} couples with collaborator {peer} at {site} ({sig}).",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaWireBinding{})}: {
			id:     "contract-delta-wire/v1",
			format: "rashomon record: route {route} changed ({delta}); consumer {sites} references it.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaTableBinding{})}: {
			id:     "contract-delta-table/v1",
			format: "rashomon record: column {column} of table {table} changed ({delta}); reader {sites} queries it.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(ContractDeltaRecordBinding{})}: {
			id:     "contract-delta-record/v1",
			format: "rashomon record: this edit changed an indexed contract; callers in the graph: {listed} listed, {more} more ({edited} edited).",
		},
		{pattern.DeclaredFact, reflect.TypeOf(PretoolFenceBinding{})}: {
			id:     "declared-fact-pretool-fence/v1",
			format: "rashomon record: target {path} is covered by spec rule {rule}, which states {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(PretoolFenceRecordBinding{})}: {
			id:     "declared-fact-pretool-fence-record/v1",
			format: "rashomon record: spec or fence rule {rule} applies ({count} path match).",
		},
	}
}
