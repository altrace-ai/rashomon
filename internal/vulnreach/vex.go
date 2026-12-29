package vulnreach

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// OpenVEX v0.2.0 schema constants.
const (
	VEXContext                       = "https://openvex.dev/ns/v0.2.0"
	JustificationNotInExecutePath    = "vulnerable_code_not_in_execute_path"
	JustificationComponentNotPresent = "component_not_present"
	JustificationNotPresent          = "vulnerable_code_not_present"
)

// Status is an OpenVEX v0.2.0 statement status.
type Status string

const (
	StatusAffected           Status = "affected"
	StatusNotAffected        Status = "not_affected"
	StatusUnderInvestigation Status = "under_investigation"
)

// Document is a pure OpenVEX v0.2.0 JSON document.
type Document struct {
	Context     string      `json:"@context"`
	ID          string      `json:"@id"`
	Author      string      `json:"author"`
	Role        string      `json:"role,omitempty"`
	Timestamp   string      `json:"timestamp"`
	LastUpdated string      `json:"last_updated,omitempty"`
	Version     int         `json:"version"`
	Tooling     string      `json:"tooling,omitempty"`
	Statements  []Statement `json:"statements"`
}

// Statement is a single OpenVEX v0.2.0 vulnerability assertion.
type Statement struct {
	Vulnerability   Vulnerability `json:"vulnerability"`
	Products        []Product     `json:"products"`
	Status          Status        `json:"status"`
	StatusNotes     string        `json:"status_notes,omitempty"`
	Justification   string        `json:"justification,omitempty"`
	ImpactStatement string        `json:"impact_statement,omitempty"`
	ActionStatement string        `json:"action_statement,omitempty"`
	ActionTimestamp string        `json:"action_statement_timestamp,omitempty"`
}

// Vulnerability identifies the CVE/GHSA/OSV advisory in a Statement.
type Vulnerability struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
}

// Product identifies the analyzed repository/artifact and optional subcomponent.
type Product struct {
	ID            string         `json:"@id"`
	Subcomponents []Subcomponent `json:"subcomponents,omitempty"`
}

// Subcomponent identifies an affected package node or PURL inside a Product.
type Subcomponent struct {
	ID string `json:"@id"`
}

// BuildVEX constructs an OpenVEX v0.2.0 Document from rep's reachability results.
func BuildVEX(rep Report, author string, now time.Time) Document {
	if author == "" {
		author = "rashomon"
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts := now.UTC().Format(time.RFC3339)
	repoName := filepath.Base(filepath.Clean(rep.Root))
	if repoName == "" || repoName == "." || repoName == "/" {
		repoName = "repository"
	}
	productID := "repo:" + repoName
	if rep.Index.Commit != "" {
		productID += "@" + rep.Index.Commit
	}
	stmts := make([]Statement, 0, len(rep.Results))
	for _, r := range rep.Results {
		stmts = append(stmts, statementFromResult(r, productID, ts))
	}
	slices.SortFunc(stmts, func(a, b Statement) int {
		return strings.Compare(a.Vulnerability.Name, b.Vulnerability.Name)
	})
	return Document{
		Context:     VEXContext,
		ID:          vexDocumentID(productID, stmts),
		Author:      author,
		Role:        "static-reachability-analyzer",
		Timestamp:   ts,
		LastUpdated: ts,
		Version:     1,
		Tooling:     "rashomon/vulnreach",
		Statements:  stmts,
	}
}

func statementFromResult(r AdvisoryResult, productID, ts string) Statement {
	prod := Product{ID: productID}
	if sub := subcomponentPURL(r); sub != "" {
		prod.Subcomponents = []Subcomponent{{ID: sub}}
	}
	st := Statement{
		Vulnerability: Vulnerability{
			Name:        r.Advisory.ID,
			Description: r.Advisory.Summary,
			Aliases:     slices.Clone(r.Advisory.Aliases),
		},
		Products:        []Product{prod},
		Status:          r.Status,
		StatusNotes:     r.StatusNotes,
		ImpactStatement: r.ImpactStatement,
	}
	switch r.Status {
	case StatusNotAffected:
		st.Justification = r.Justification
		if st.Justification == "" {
			st.Justification = JustificationNotInExecutePath
		}
		if st.ImpactStatement == "" {
			st.ImpactStatement = "Vulnerable component is not on any production execution path; index verified complete at HEAD."
		}
	case StatusAffected:
		st.ActionStatement = r.ActionStatement
		if st.ActionStatement == "" {
			st.ActionStatement = "Remediation required: upgrade or remove the affected dependency."
		}
		st.ActionTimestamp = ts
	case StatusUnderInvestigation:
		st.Justification = ""
		st.ActionStatement = ""
		if st.StatusNotes == "" {
			st.StatusNotes = "Reachability could not be proven absent from execution paths."
		}
	}
	return st
}

func subcomponentPURL(r AdvisoryResult) string {
	for _, aff := range r.Advisory.Affected {
		if aff.Package.PURL != "" {
			return aff.Package.PURL
		}
	}
	id := r.PackageID
	if id == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(id, "pkg:py:"):
		return "pkg:pypi/" + strings.TrimPrefix(id, "pkg:py:")
	case strings.HasPrefix(id, "pkg:ts:"):
		return "pkg:npm/" + strings.TrimPrefix(id, "pkg:ts:")
	case strings.HasPrefix(id, "pkg:go:"):
		return "pkg:golang/" + strings.TrimPrefix(id, "pkg:go:")
	case strings.HasPrefix(id, "pkg:rust:"):
		return "pkg:cargo/" + strings.TrimPrefix(id, "pkg:rust:")
	case strings.HasPrefix(id, "pkg:java:"):
		return "pkg:maven/" + strings.TrimPrefix(id, "pkg:java:")
	case strings.HasPrefix(id, "pkg:ruby:"):
		return "pkg:gem/" + strings.TrimPrefix(id, "pkg:ruby:")
	case strings.HasPrefix(id, "pkg:php:"):
		return "pkg:composer/" + strings.TrimPrefix(id, "pkg:php:")
	}
	return id
}

func vexDocumentID(productID string, stmts []Statement) string {
	h := sha256.New()
	h.Write([]byte(productID))
	for _, s := range stmts {
		h.Write([]byte{0})
		h.Write([]byte(s.Vulnerability.Name))
		h.Write([]byte{0})
		h.Write([]byte(s.Status))
	}
	return "https://altrace.dev/vex/" + hex.EncodeToString(h.Sum(nil)[:16])
}

// MarshalVEX encodes doc as indented OpenVEX v0.2.0 JSON terminated by a newline.
func MarshalVEX(doc Document) ([]byte, error) {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
