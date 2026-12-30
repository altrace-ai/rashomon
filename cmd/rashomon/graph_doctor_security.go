package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/vulnreach"
)

type doctorSecurityReport struct {
	HarnessFindings      []harnessaudit.Finding     `json:"harness_findings,omitempty"`
	HarnessTruncated     bool                       `json:"harness_truncated,omitempty"`
	HarnessUnread        int                        `json:"harness_unread,omitempty"`
	HarnessUnreadReasons []string                   `json:"harness_unread_reasons,omitempty"`
	MCPBaselineChecked   bool                       `json:"mcp_baseline_checked"`
	Stage0Hits           []vulnreach.Stage0Hit      `json:"stage0_hits,omitempty"`
	IndexComplete        bool                       `json:"index_complete"`
	IndexReason          string                     `json:"index_reason,omitempty"`
	Advisories           []vulnreach.AdvisoryResult `json:"advisories,omitempty"`
	OpenVEX              *vulnreach.Document        `json:"openvex,omitempty"`
}

type doctorSecurityOpts struct {
	enabled    bool
	approveMCP bool
	advisories []string
	openvex    bool
	openvexOut string
	ami        *vulnreach.AMIConfig
}

func (o *doctorSecurityOpts) ensureAMI() *vulnreach.AMIConfig {
	if o.ami == nil {
		o.ami = &vulnreach.AMIConfig{}
	}
	return o.ami
}

func nextFlagVal(args []string, i *int, flag string) (string, error) {
	if val, ok := strings.CutPrefix(args[*i], flag+"="); ok {
		if val == "" {
			return "", fmt.Errorf("%s needs a value", flag)
		}
		return val, nil
	}
	if *i+1 >= len(args) {
		return "", fmt.Errorf("%s needs a value", flag)
	}
	*i++
	return args[*i], nil
}

func parseDoctorFlags(args []string) (rest []string, asJSON bool, sec doctorSecurityOpts, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "--security":
			sec.enabled = true
		case a == "--approve-mcp":
			sec.enabled, sec.approveMCP = true, true
		case a == "--openvex":
			sec.enabled, sec.openvex = true, true
		case a == "--advisories" || strings.HasPrefix(a, "--advisories="):
			val, verr := nextFlagVal(args, &i, "--advisories")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.advisories = append(sec.advisories, val)
		case a == "--openvex-out" || strings.HasPrefix(a, "--openvex-out="):
			val, verr := nextFlagVal(args, &i, "--openvex-out")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled, sec.openvex = true, true
			if val != "-" {
				sec.openvexOut = val
			}
		case a == "--ami-arch" || strings.HasPrefix(a, "--ami-arch="):
			val, verr := nextFlagVal(args, &i, "--ami-arch")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.ensureAMI().TargetArch = val
		case a == "--ami-os" || strings.HasPrefix(a, "--ami-os="):
			val, verr := nextFlagVal(args, &i, "--ami-os")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.ensureAMI().TargetOS = val
		case a == "--ami-glibc" || strings.HasPrefix(a, "--ami-glibc="):
			val, verr := nextFlagVal(args, &i, "--ami-glibc")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.ensureAMI().TargetGLIBC = val
		case a == "--ami-kernel-config" || strings.HasPrefix(a, "--ami-kernel-config="):
			val, verr := nextFlagVal(args, &i, "--ami-kernel-config")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.ensureAMI().KernelConfigPath = val
		case a == "--ami-artifact" || strings.HasPrefix(a, "--ami-artifact="):
			val, verr := nextFlagVal(args, &i, "--ami-artifact")
			if verr != nil {
				return nil, false, sec, verr
			}
			sec.enabled = true
			sec.ensureAMI().ArtifactPaths = append(sec.ensureAMI().ArtifactPaths, val)
		case strings.HasPrefix(a, "-"):
			return nil, false, sec, fmt.Errorf("unknown argument %q", a)
		default:
			rest = append(rest, a)
		}
	}
	return rest, asJSON, sec, nil
}

func (r *doctorReport) runSecurity(opts doctorSecurityOpts, asJSON bool, stdout io.Writer) (bool, error) {
	hOpts := harnessaudit.Options{ApproveMCP: opts.approveMCP}
	if opts.approveMCP {
		st, err := openStore()
		if err != nil {
			return false, err
		}
		hOpts.StoreRoot, hOpts.StoreKey = st.Root(), st.Key()
	} else if st, err := openStoreForRead(); err == nil {
		hOpts.StoreRoot, hOpts.StoreKey = st.Root(), st.Key()
	}
	hRep, err := harnessaudit.Run(r.Root, hOpts)
	if err != nil {
		return false, err
	}
	vRep, err := vulnreach.Analyze(vulnreach.Options{
		Root:          r.Root,
		AdvisoryFiles: opts.advisories,
		HarnessReport: &hRep,
		AMIConfig:     opts.ami,
	})
	if err != nil {
		return false, err
	}
	r.Security = &doctorSecurityReport{
		HarnessFindings:      hRep.Findings,
		HarnessTruncated:     hRep.Truncated,
		HarnessUnread:        hRep.UnreadCount,
		HarnessUnreadReasons: hRep.UnreadReasons,
		MCPBaselineChecked:   hRep.MCPBaselineChecked,
		Stage0Hits:           vRep.Stage0Hits,
		IndexComplete:        vRep.Index.Complete,
		IndexReason:          vRep.Index.Reason,
		Advisories:           vRep.Results,
		OpenVEX:              &vRep.VEX,
	}
	if !opts.openvex {
		return false, nil
	}
	vexBytes, err := vulnreach.MarshalVEX(vRep.VEX)
	if err != nil {
		return false, err
	}
	if opts.openvexOut != "" && opts.openvexOut != "-" {
		if _, serr := os.Lstat(opts.openvexOut); serr == nil {
			return false, fmt.Errorf("--openvex-out %q already exists; refusing to overwrite", opts.openvexOut)
		}
		return false, writeShareFile(opts.openvexOut, vexBytes)
	}
	if asJSON {
		return false, nil
	}
	_, err = stdout.Write(vexBytes)
	return true, err
}

func printDoctorSecurity(w io.Writer, sec *doctorSecurityReport) {
	fmt.Fprintf(w, "\nsecurity:\n  harness findings: %d\n", len(sec.HarnessFindings))
	if sec.HarnessTruncated || sec.HarnessUnread > 0 {
		fmt.Fprintf(w, "  AUDIT INCOMPLETE: truncated=%v unread=%d", sec.HarnessTruncated, sec.HarnessUnread)
		if len(sec.HarnessUnreadReasons) > 0 {
			fmt.Fprintf(w, " (%s)", shown(strings.Join(sec.HarnessUnreadReasons, ", ")))
		}
		fmt.Fprintln(w)
	}
	if !sec.MCPBaselineChecked {
		fmt.Fprintln(w, "  mcp baseline: not checked (approve with: rashomon graph doctor --security --approve-mcp)")
	}
	for _, f := range sec.HarnessFindings {
		fmt.Fprintf(w, "    [%s] %s %s: %s\n", shown(string(f.Severity)), shown(f.Kind), shown(f.Path), shown(f.Detail))
	}
	fmt.Fprintf(w, "  stage0 startup/install hooks: %d\n", len(sec.Stage0Hits))
	fmt.Fprintf(w, "  advisories evaluated: %d (index complete=%v)\n", len(sec.Advisories), sec.IndexComplete)
	for _, a := range sec.Advisories {
		fmt.Fprintf(w, "    %s: %s (%s)\n", shown(a.Advisory.ID), shown(string(a.Status)), shown(a.Stage))
	}
}
