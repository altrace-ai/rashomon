package xray

import (
	"bytes"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/gad"
	"github.com/altrace-ai/rashomon/v2/internal/report"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/ui/reportview"
)

func usedReport(t *testing.T, s report.Session, js string) string {
	t.Helper()
	rep := &report.Report{
		GeneratedAtUnixMS: 1735200000000,
		Sessions:          []report.Session{s},
	}
	b, err := reportview.Render(reportview.Page{Report: rep})
	if err != nil {
		t.Fatal(err)
	}
	const helpers = `const one = s => document.querySelector(s), all = s => [...document.querySelectorAll(s)];
const say = (k, v) => document.body.setAttribute("data-" + k, v);
`
	return dom(t, bytes.Replace(b, []byte("</body>"), []byte("<script>"+helpers+js+"</script></body>"), 1))
}

func TestReportHTML_CallExplorerRendersLinksUnattributedDroppedAndOutcomes(t *testing.T) {
	n4 := 4
	s := report.Session{
		SessionID:    "sess-clean",
		Coverage:     report.Coverage{State: store.StateVerified},
		Declarations: report.Declarations{Recorded: 5, ByVerbClass: map[string]int{"read": 5}},
		Executions:   report.Executions{Recorded: 3},
		Transcripts: []report.Transcript{{
			Path: "/tmp/t.jsonl", Readable: true, Status: report.TranscriptRead,
			IDsInTranscript: &n4, ResultsInTranscript: &n4, IDsRecorded: 4, IDsExecuted: 3,
		}},
		Chains: report.Chains{
			Prompts: []report.Chain{
				{PromptID: "p1", Links: []report.Link{
					{Seq: 1, ToolUseID: "u1", ToolName: "Bash", Program: "pytest", VerbClass: "test", Outcome: "failed", Outcomes: []string{"failed"}},
					{Seq: 2, ToolUseID: "u2", ToolName: "Edit", VerbClass: "write", Outcome: "ok", Outcomes: []string{"ok"}},
				}},
				{PromptID: "p2", Links: []report.Link{
					{Seq: 3, ToolUseID: "u3", ToolName: "Bash", Program: "rm", VerbClass: "write", Outcome: report.LinkOutcomeDenied},
				}},
			},
			Unattributed: []report.Link{
				{Seq: 4, ToolUseID: "u4", ToolName: "Read", VerbClass: "read", Outcome: report.LinkOutcomeNoRecord},
			},
			Dropped: []report.Link{
				{ToolUseID: "drop_99", ToolName: report.LinkUnknown, VerbClass: report.LinkUnknown, Outcome: report.LinkUnknown},
			},
		},
	}
	html := usedReport(t, s, `
const summaries = all("details.prompt-box summary").map(n => n.textContent.replace(/\s+/g, " ").trim());
say("boxes", summaries.join(" | "));
say("rows", all("details.prompt-box tbody tr").length);
say("tools", all("details.prompt-box tbody tr td:nth-child(2)").map(n => n.textContent).join(","));
const search = one(".chain-tools input");
search.value = "drop_99";
search.dispatchEvent(new Event("input"));
say("filtered", all("details.prompt-box tbody tr").filter(n => !n.hidden).length);
`)
	holds(t, html,
		`boxes="Prompt 1 p1 2 calls 1 failure | Prompt 2 p2 1 call 1 denied | Calls under no prompt 1 call 1 unobserved / incomplete | Dropped declarations terminal record without declaration 1 call 1 unobserved / incomplete"`,
		`rows="5"`,
		`tools="Bash,Edit,Bash,Read,unknown"`,
		`filtered="1"`,
	)
}

func TestReportHTML_StopAndRecordingVerdictsMatchFailClosedGoRules(t *testing.T) {
	greenSeq := int64(2)
	baseGates := []report.AutosteerGate{{Name: "go", Kind: "test", State: "green", LastGreenSeq: &greenSeq}}

	cases := []struct {
		name     string
		session  report.Session
		wantStop string
		wantRec  string
		wantAttn int
	}{
		{
			name: "incomplete stop json:- field fails closed",
			session: report.Session{
				SessionID:   "s-inc",
				Coverage:    report.Coverage{State: store.StateVerified},
				Transcripts: []report.Transcript{{Path: "/t", Status: report.TranscriptMissing}},
				Autosteer: &report.Autosteer{
					Stop:  &report.AutosteerStop{Seq: 3, Row: "verified", Incomplete: true},
					Gates: baseGates,
				},
			},
			wantStop: "warn:Task completion not verified",
			wantRec:  "warn:Recording not checked against a transcript",
			wantAttn: 1,
		},
		{
			name: "unrebuilt stop fails closed",
			session: report.Session{
				SessionID: "s-unreb",
				Coverage:  report.Coverage{State: store.StateVerified},
				Autosteer: &report.Autosteer{
					Stop:  &report.AutosteerStop{Seq: 4, Row: "verified", From: report.StopFromUnrebuilt},
					Gates: baseGates,
				},
			},
			wantStop: "warn:Task completion not verified",
			wantRec:  "warn:Recording not checked against a transcript",
			wantAttn: 1,
		},
		{
			name: "open repository beside verified row fails closed",
			session: report.Session{
				SessionID: "s-repo",
				Coverage:  report.Coverage{State: store.StateVerified},
				Autosteer: &report.Autosteer{
					Stop:  &report.AutosteerStop{Seq: 5, Row: "verified", Sentence: "1 file edited"},
					Gates: baseGates,
					Repos: &report.AutosteerRepos{
						Open: true,
						List: []report.AutosteerRepo{{Name: "analytics-service", Home: false, Form: report.RepoOpen, WriteSeq: 2}},
					},
				},
			},
			wantStop: "warn:Task completion not verified",
			wantRec:  "warn:Recording not checked against a transcript",
			wantAttn: 1,
		},
		{
			name: "unresolved finding blocks quiet ran_only stop and surfaces attention",
			session: report.Session{
				SessionID: "s-find; echo pwn",
				Coverage:  report.Coverage{State: store.StateVerified},
				Autosteer: &report.Autosteer{
					Stop:     &report.AutosteerStop{Seq: 6, Row: "ran_only"},
					Gates:    baseGates,
					Findings: []report.AutosteerFinding{{ID: "f1", Pattern: "p1", State: "open", Seq: 2}},
				},
				Destinations: report.Destinations{
					Rewritten: []report.Rewritten{{ToolUseID: "rw_1", ToolName: "Bash"}},
				},
				SilentFailures: report.SilentFailures{Failed: 2, FailedLookups: 2, FinalMessageAvailable: false},
				GAD: &gad.Report{
					Observations: 2,
					Totals:       []gad.Total{{Bucket: gad.Defiance, Groups: 1}},
					Groups:       []gad.Group{{Bucket: gad.Defiance, Key: "rule:no-float"}},
				},
			},
			wantStop: "warn:Task completion not verified",
			wantRec:  "warn:Recording not checked against a transcript",
			wantAttn: 5,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			html := usedReport(t, tc.session, `
const cards = all(".hero .verdict-card");
const toneOf = n => ["good", "warn", "bad", "neutral"].find(c => n.classList.contains(c)) || "none";
say("stop", toneOf(cards[0]) + ":" + one(".hero .verdict-card:nth-child(1) .status-title").textContent);
say("rec", toneOf(cards[1]) + ":" + one(".hero .verdict-card:nth-child(2) .status-title").textContent);
say("greenpills", all(".hero .verdict-card:nth-child(1) .pill.green").length);
say("attn", all(".attn-list .attn").length);
say("clean", all(".clean-banner").length);
const kpis = all(".kpis .kpi small").map(n => n.textContent);
say("failkpi", kpis[3]);
const cmds = all(".cmd-row code").map(n => n.textContent).join("|");
say("quoted", cmds.includes("'s-find; echo pwn'"));
`)
			holds(t, html,
				`stop="`+tc.wantStop+`"`,
				`rec="`+tc.wantRec+`"`,
				`clean="0"`,
			)
			if tc.name == "incomplete stop json:- field fails closed" {
				holds(t, html, `greenpills="0"`)
			}
			if tc.name == "unresolved finding blocks quiet ran_only stop and surfaces attention" {
				holds(t, html, `attn="5"`, `failkpi="lookups or missing-program probes only"`, `quoted="true"`)
			}
		})
	}
}

func TestReportHTML_UnreadSectionsNeverClaimZeroOrClean(t *testing.T) {
	s := report.Session{
		SessionID:      "s-unread",
		Coverage:       report.Coverage{State: store.StateVerified},
		SilentFailures: report.SilentFailures{Failed: 1, FinalMessageAvailable: false},
	}
	html := usedReport(t, s, `
say("clean", all(".clean-banner").length);
say("unread", all(".unread-banner").length);
say("failkpi", all(".kpis .kpi small")[3].textContent);
say("testkpi", all(".kpis .kpi strong")[2].textContent + ":" + all(".kpis .kpi small")[2].textContent);
say("guidekpi", all(".kpis .kpi strong")[1].textContent + ":" + all(".kpis .kpi small")[1].textContent);
const gadText = all(".gad3 .card").map(n => n.textContent).join(" || ");
say("gad", [
  gadText.includes("Project knowledge was not read here."),
  gadText.includes("Rashomon guidance record was not read"),
  gadText.includes("Contradictions: not read here."),
  gadText.includes("Last Stop: not recorded or not read."),
  !gadText.includes("Zero rule or claim contradictions"),
  !gadText.includes("All recorded executions matched"),
  !gadText.includes("were needed")
].join(","));
`)
	holds(t, html,
		`clean="0"`,
		`unread="1"`,
		`failkpi="final message not read"`,
		`testkpi="–:not measured"`,
		`guidekpi="–:Rashomon record not read"`,
		`gad="true,true,true,true,true,true,true"`,
	)
	if strings.Contains(html, "all accounted for") {
		t.Error("HTML report still contains 'all accounted for'")
	}
}

func TestReportHTML_FiltersUnattributedOpensNewestAndSlashFocusesSearch(t *testing.T) {
	n3 := 3
	rep := &report.Report{
		GeneratedAtUnixMS:     1735200000000,
		CallsWithoutSessionID: &n3,
		Sessions: []report.Session{
			{SessionID: store.UnattributedSession, Declarations: report.Declarations{Recorded: 3}},
			{SessionID: "older-sess", Declarations: report.Declarations{Recorded: 1}},
			{SessionID: "newest-sess", Declarations: report.Declarations{Recorded: 2}, Chains: report.Chains{
				Unattributed: []report.Link{{Seq: 1, ToolUseID: "u1", ToolName: "Read", VerbClass: "read", Outcome: "ok"}},
			}},
		},
	}
	b, err := reportview.Render(reportview.Page{Report: rep})
	if err != nil {
		t.Fatal(err)
	}
	const helpers = `const one = s => document.querySelector(s), all = s => [...document.querySelectorAll(s)];
const say = (k, v) => document.body.setAttribute("data-" + k, v);
`
	js := `
say("opts", all("#session-pick option").length);
say("shown", one("#meta-top code").textContent);
document.dispatchEvent(new KeyboardEvent("keydown", { key: "/", bubbles: true }));
say("focused", document.activeElement === one(".chain-tools input"));
`
	html := dom(t, bytes.Replace(b, []byte("</body>"), []byte("<script>"+helpers+js+"</script></body>"), 1))
	holds(t, html, `opts="2"`, `shown="session newest-sess"`, `focused="true"`)
}

func TestReportHTML_MasksStoreMACAndRedactedGateDigests(t *testing.T) {
	seq := int64(4)
	rep := &report.Report{
		GeneratedAtUnixMS: 1735200000000,
		Sessions: []report.Session{{
			SessionID: "sess-mac",
			Coverage:  report.Coverage{State: store.StateVerified},
			Autosteer: &report.Autosteer{
				Stop:  &report.AutosteerStop{Seq: 5, Row: "verified", Sentence: "verified - 'secret.corp.example' passed"},
				Gates: []report.AutosteerGate{{Name: "secret.corp.example", Kind: "test", State: "green", LastGreenSeq: &seq}},
			},
			Knowledge: &report.Knowledge{
				Project:  "/work/secret-repo",
				Retained: report.Retained{BindingsUnsigned: true},
			},
		}},
	}
	red := report.Redact(rep, []byte("install-secret-key"))
	b, err := reportview.Render(reportview.Page{Report: red})
	if err != nil {
		t.Fatal(err)
	}
	const helpers = `const one = s => document.querySelector(s), all = s => [...document.querySelectorAll(s)];
const say = (k, v) => document.body.setAttribute("data-" + k, v);
`
	html := dom(t, bytes.Replace(b, []byte("</body>"), []byte("<script>"+helpers+`
say("stopbody", one(".hero .verdict-card:nth-child(1) .status-body").textContent);
say("pills", all(".hero .verdict-card:nth-child(1) .pill").map(n => n.textContent).join("|"));
say("gad", all(".gad3 .card")[0].textContent);
`+"</script></body>"), 1))
	for _, bad := range []string{"lacks store MAC", "HMAC-redacted", "secret.corp.example"} {
		if strings.Contains(html, bad) {
			t.Errorf("report HTML leaked %q", bad)
		}
	}
	if !strings.Contains(html, "spec-trust.json is unsigned (no spec rules checked).") {
		t.Errorf("report HTML missing clean unsigned-spec wording")
	}
	if !strings.Contains(html, "gate #1 (redacted)") {
		t.Errorf("report HTML did not mask redacted gate digest in pills: %s", html)
	}
}
