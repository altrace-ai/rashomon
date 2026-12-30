package clientaudit

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"strconv"
	"strings"
)

// FormatText renders a concise, deterministic human-readable summary of rep.
func FormatText(w io.Writer, rep Report) error {
	var b strings.Builder
	b.WriteString("client-audit: manual local transparency & anti-sabotage report (0 network)\n")
	fmt.Fprintf(&b, "  targets scanned : %d\n", len(rep.ScannedTargets))
	fmt.Fprintf(&b, "  bundles / asar  : %d (%d entries, %d bytes)\n", rep.BundlesScanned, rep.EntriesScanned, rep.BytesScanned)
	fmt.Fprintf(&b, "  memory & skills : %d\n", rep.MemoryScanned)
	if rep.Session != nil && (rep.Session.TurnsAudited > 0 || rep.Session.TranscriptPath != "") {
		models := "none"
		if len(rep.Session.ModelsObserved) > 0 {
			models = strings.Join(rep.Session.ModelsObserved, ", ")
		}
		fmt.Fprintf(&b, "  session audited : %s (%d turns; models: %s)\n",
			nonEmptyOr(rep.Session.SessionID, "(unnamed)"), rep.Session.TurnsAudited, models)
		fmt.Fprintf(&b, "  session counters: swaps=%d thinking_drops=%d non_zdr_reads=%d sabotage=%d\n",
			rep.Session.ModelSwaps, rep.Session.ThinkingDrops, rep.Session.NonZDRReads, rep.Session.SabotageFindings)
	}
	if rep.Truncated {
		b.WriteString("  note            : scan reached byte or file cap (results bounded)\n")
	}
	if len(rep.Findings) == 0 {
		b.WriteString("\nstatus: clean (0 findings)\n")
		_, err := io.WriteString(w, b.String())
		return err
	}
	fmt.Fprintf(&b, "\nfindings (%d):\n", len(rep.Findings))
	for _, f := range rep.Findings {
		loc := f.Target
		if f.Entry != "" {
			loc += "#" + f.Entry
		}
		if f.Line > 0 {
			loc += ":" + strconv.Itoa(f.Line)
		}
		ind := ""
		if f.Indicator != "" {
			ind = " [" + f.Indicator + "]"
		}
		fmt.Fprintf(&b, "  [%s] (%s) %s%s\n    at %s\n    %s\n",
			strings.ToUpper(string(f.Severity)), f.Lens, f.Kind, ind, loc, f.Detail)
	}
	fmt.Fprintf(&b, "\nstatus: %d finding(s)\n", len(rep.Findings))
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderHTML produces a self-contained, CSP-locked (`default-src 'none'`)
// offline HTML report with zero external requests and zero raw file secrets.
func RenderHTML(rep Report) []byte {
	var b bytes.Buffer
	crit, high, med, info := countBySeverity(rep.Findings)

	b.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width,initial-scale=1">`)
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">`)
	b.WriteString(`<title>Rashomon Client-Audit — Offline Transparency Report</title><style>`)
	b.WriteString(htmlStyles)
	b.WriteString(`</style></head><body><main>`)
	b.WriteString(`<header><h1>Rashomon Client-Audit</h1>`)
	b.WriteString(`<p class="sub">Manual, on-demand local client bundle, persistent memory, and session integrity report · 0 network calls · 0 raw content stored</p></header>`)

	b.WriteString(`<section class="grid">`)
	writeCard(&b, "Findings", strconv.Itoa(len(rep.Findings)),
		fmt.Sprintf("%d critical · %d high · %d medium · %d info", crit, high, med, info))
	writeCard(&b, "Bundles & ASAR", strconv.Itoa(rep.BundlesScanned),
		fmt.Sprintf("%d entries · %d KiB scanned", rep.EntriesScanned, rep.BytesScanned/1024))
	writeCard(&b, "Memory & Skills", strconv.Itoa(rep.MemoryScanned),
		fmt.Sprintf("%d CBOM components hashed", len(rep.Components)))
	if rep.Session != nil {
		writeCard(&b, "Session Audit", strconv.Itoa(rep.Session.TurnsAudited)+" turns",
			fmt.Sprintf("swaps=%d · non-ZDR=%d · sabotage=%d", rep.Session.ModelSwaps, rep.Session.NonZDRReads, rep.Session.SabotageFindings))
	}
	b.WriteString(`</section>`)

	writeFindingsTable(&b, rep.Findings)
	writeComponentsTable(&b, rep.Components)

	b.WriteString(`</main></body></html>`)
	return b.Bytes()
}

func countBySeverity(findings []Finding) (crit, high, med, info int) {
	for _, f := range findings {
		switch f.Severity {
		case SeverityCritical:
			crit++
		case SeverityHigh:
			high++
		case SeverityMedium:
			med++
		default:
			info++
		}
	}
	return crit, high, med, info
}

func writeCard(b *bytes.Buffer, title, metric, note string) {
	b.WriteString(`<div class="card"><div class="k">`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</div><div class="v">`)
	b.WriteString(html.EscapeString(metric))
	b.WriteString(`</div><div class="n">`)
	b.WriteString(html.EscapeString(note))
	b.WriteString(`</div></div>`)
}

func writeFindingsTable(b *bytes.Buffer, findings []Finding) {
	b.WriteString(`<section><h2>Findings (` + strconv.Itoa(len(findings)) + `)</h2>`)
	if len(findings) == 0 {
		b.WriteString(`<p class="ok">Clean — zero hidden beacon, self-authored rule, model-swap, non-ZDR exposure, or silent sabotage findings detected.</p></section>`)
		return
	}
	b.WriteString(`<table><thead><tr><th>Severity</th><th>Lens</th><th>Kind</th><th>Location</th><th>Indicator</th><th>Detail</th></tr></thead><tbody>`)
	for _, f := range findings {
		loc := f.Target
		if f.Entry != "" {
			loc += "#" + f.Entry
		}
		if f.Line > 0 {
			loc += ":" + strconv.Itoa(f.Line)
		}
		sev := html.EscapeString(string(f.Severity))
		b.WriteString(`<tr><td><span class="sev sev-` + sev + `">` + strings.ToUpper(sev) + `</span></td><td>`)
		b.WriteString(html.EscapeString(string(f.Lens)) + `</td><td><code>` + html.EscapeString(f.Kind) + `</code></td><td><code>`)
		b.WriteString(html.EscapeString(loc) + `</code></td><td><code>` + html.EscapeString(f.Indicator) + `</code></td><td>`)
		b.WriteString(html.EscapeString(f.Detail) + `</td></tr>`)
	}
	b.WriteString(`</tbody></table></section>`)
}

func writeComponentsTable(b *bytes.Buffer, comps []ComponentHash) {
	if len(comps) == 0 {
		return
	}
	b.WriteString(`<section><h2>Client Bill of Materials (` + strconv.Itoa(len(comps)) + `)</h2>`)
	b.WriteString(`<table><thead><tr><th>Category</th><th>Path</th><th>Bytes</th><th>SHA-256</th></tr></thead><tbody>`)
	for _, c := range comps {
		b.WriteString(`<tr><td>` + html.EscapeString(c.Category) + `</td><td><code>` + html.EscapeString(c.Path) + `</code></td><td>`)
		b.WriteString(strconv.FormatInt(c.Size, 10) + `</td><td><code>` + html.EscapeString(c.SHA256) + `</code></td></tr>`)
	}
	b.WriteString(`</tbody></table></section>`)
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

const htmlStyles = `:root{--bg:#f8fafc;--fg:#0f172a;--muted:#475569;--card:#ffffff;--border:#e2e8f0;--code:#f1f5f9}
@media(prefers-color-scheme:dark){:root{--bg:#0b1120;--fg:#f1f5f9;--muted:#94a3b8;--card:#111827;--border:#1e293b;--code:#1e293b}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}
main{max-width:1180px;margin:0 auto;padding:28px 20px}h1{margin:0 0 6px;font-size:22px}h2{margin:26px 0 10px;font-size:16px}
.sub{margin:0 0 20px;color:var(--muted)}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px}
.card{background:var(--card);border:1px solid var(--border);border-radius:8px;padding:14px}.k{font-size:12px;color:var(--muted);text-transform:uppercase}
.v{font-size:24px;font-weight:700;margin:4px 0}.n{font-size:12px;color:var(--muted)}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--border);border-radius:8px;overflow:hidden}
th,td{text-align:left;padding:9px 11px;border-bottom:1px solid var(--border);vertical-align:top;font-size:13px}
th{font-size:11px;text-transform:uppercase;color:var(--muted)}code{background:var(--code);padding:2px 5px;border-radius:4px;font-size:12px;word-break:break-all}
.sev{display:inline-block;padding:2px 7px;border-radius:99px;font-size:11px;font-weight:700}
.sev-critical{background:#fee2e2;color:#991b1b}.sev-high{background:#ffedd5;color:#9a3412}
.sev-medium{background:#fef9c3;color:#854d0e}.sev-info{background:#e0f2fe;color:#075985}
.ok{background:var(--card);border:1px solid var(--border);padding:14px;border-radius:8px;color:#15803d;font-weight:600}`
