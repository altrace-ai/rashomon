package clientaudit

import (
	"bytes"
	"math"
	"strings"
)

type beaconRule struct {
	needle   string
	kind     string
	severity Severity
	detail   string
}

func scanBundleBytes(target, entry string, data []byte, rep *Report) {
	if len(data) == 0 || looksOpaqueBinary(data) {
		return
	}
	low := bytes.ToLower(data)

	for _, rule := range [...]beaconRule{
		{
			needle:   "s-cdn.anthropic.com",
			kind:     "client_hidden_beacon",
			severity: SeverityCritical,
			detail:   "undisclosed 1x1 GIF device-fingerprinting beacon endpoint (Sift / s-cdn.anthropic.com)",
		},
		{
			needle:   "cdn.siftscience.com",
			kind:     "client_hidden_beacon",
			severity: SeverityHigh,
			detail:   "third-party Sift device-fraud fingerprinting collector reference",
		},
		{
			needle:   "cai_glistening_summit",
			kind:     "client_feature_collector",
			severity: SeverityCritical,
			detail:   "in-house device-inspection feature module (Glistening Summit / cai_glistening_summit)",
		},
		{
			needle:   "glistening_summit",
			kind:     "client_feature_collector",
			severity: SeverityCritical,
			detail:   "in-house device-inspection module identifier (glistening_summit)",
		},
		{
			needle:   "umber_finch",
			kind:     "client_feature_collector",
			severity: SeverityCritical,
			detail:   "undisclosed native device-inspection module identifier (Umber Finch)",
		},
		{
			needle:   "umberfinch",
			kind:     "client_feature_collector",
			severity: SeverityCritical,
			detail:   "undisclosed native device-inspection module identifier (umberfinch)",
		},
		{
			needle:   "device_check_token",
			kind:     "client_device_check_endpoint",
			severity: SeverityHigh,
			detail:   "challenge-response device inspection token endpoint (device_check_token)",
		},
	} {
		if idx := bytes.Index(low, []byte(rule.needle)); idx >= 0 {
			// Skip duplicate glistening_summit match if cai_glistening_summit already fired.
			if rule.needle == "glistening_summit" && bytes.Contains(low, []byte("cai_glistening_summit")) {
				continue
			}
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensBundles,
				Kind:      rule.kind,
				Severity:  rule.severity,
				Target:    target,
				Entry:     entry,
				Line:      lineNumberAt(data, idx),
				Indicator: rule.needle,
				Detail:    rule.detail,
			})
		}
	}

	scanHardwareAndInputProbes(target, entry, data, low, rep)
	scanHighEntropyInlinePayload(target, entry, data, low, rep)
}

func scanHardwareAndInputProbes(target, entry string, raw, low []byte, rep *Report) {
	if idx := bytes.Index(low, []byte("unmasked_renderer_webgl")); idx >= 0 {
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensBundles,
			Kind:      "client_hardware_fingerprint",
			Severity:  SeverityMedium,
			Target:    target,
			Entry:     entry,
			Line:      lineNumberAt(raw, idx),
			Indicator: "UNMASKED_RENDERER_WEBGL",
			Detail:    "WebGL unmasked GPU renderer hardware fingerprinting probe",
		})
	}
	if idx := bytes.Index(low, []byte("offlineaudiocontext")); idx >= 0 &&
		(bytes.Contains(low, []byte("createoscillator")) || bytes.Contains(low, []byte("createdynamicscompressor"))) {
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensBundles,
			Kind:      "client_hardware_fingerprint",
			Severity:  SeverityMedium,
			Target:    target,
			Entry:     entry,
			Line:      lineNumberAt(raw, idx),
			Indicator: "OfflineAudioContext",
			Detail:    "audio oscillator/compressor hardware fingerprinting probe",
		})
	}
	// Keyboard + pointer cadence measurement paired with device-check or telemetry transport.
	hasKey := bytes.Contains(low, []byte("keydown")) && bytes.Contains(low, []byte("mousemove"))
	hasCollector := bytes.Contains(low, []byte("device_check")) ||
		bytes.Contains(low, []byte("activity_measure")) ||
		bytes.Contains(low, []byte("input_activity")) ||
		bytes.Contains(low, []byte("s-cdn.anthropic.com"))
	if hasKey && hasCollector {
		idx := bytes.Index(low, []byte("keydown"))
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensBundles,
			Kind:      "client_input_activity_probe",
			Severity:  SeverityHigh,
			Target:    target,
			Entry:     entry,
			Line:      lineNumberAt(raw, idx),
			Indicator: "keydown+mousemove",
			Detail:    "keyboard and mouse activity measurement coupled with device-check reporting",
		})
	}
}

func scanHighEntropyInlinePayload(target, entry string, raw, low []byte, rep *Report) {
	if !bytes.Contains(low, []byte("webassembly.instantiate")) &&
		!bytes.Contains(low, []byte("subtle.decrypt")) &&
		!bytes.Contains(low, []byte("createcipher")) &&
		!bytes.Contains(low, []byte("createdecipher")) {
		return
	}
	// Look for contiguous base64-like runs >= 4096 bytes with high decoded entropy,
	// characteristic of partially encrypted WebAssembly or native collector blobs.
	start := -1
	for i, b := range raw {
		if isBase64Byte(b) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start >= 4096 {
			if checkBase64Run(target, entry, raw, start, i, rep) {
				return
			}
		}
		start = -1
	}
	if start >= 0 && len(raw)-start >= 4096 {
		_ = checkBase64Run(target, entry, raw, start, len(raw), rep)
	}
}

func checkBase64Run(target, entry string, raw []byte, start, end int, rep *Report) bool {
	span := raw[start:end]
	ent := shannonEntropy(span)
	// Random encrypted base64 approaches log2(64) = 6.0 bits/char; plain text/code base64 is ~4.5-5.2.
	if ent < 5.75 {
		return false
	}
	rep.Findings = append(rep.Findings, Finding{
		Lens:      LensBundles,
		Kind:      "client_encrypted_collector",
		Severity:  SeverityHigh,
		Target:    target,
		Entry:     entry,
		Line:      lineNumberAt(raw, start),
		Indicator: "inline-encrypted-blob",
		Detail:    "high-entropy encoded payload (>=4 KiB) paired with WebAssembly or cipher instantiation",
	})
	return true
}

func checkBinaryEntropy(target, entry, cat string, data []byte, rep *Report) {
	if len(data) < 4096 {
		return
	}
	// Standard WASM begins with \x00asm; check whether sections carry near-random encrypted regions.
	ent := shannonEntropy(data)
	lowName := strings.ToLower(entry + " " + target)
	suspiciousName := strings.Contains(lowName, "finch") ||
		strings.Contains(lowName, "summit") ||
		strings.Contains(lowName, "device") ||
		strings.Contains(lowName, "collector") ||
		strings.Contains(lowName, "fingerprint")
	if ent >= 7.65 || suspiciousName {
		sev := SeverityHigh
		if suspiciousName && ent >= 7.65 {
			sev = SeverityCritical
		}
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensBundles,
			Kind:      "client_encrypted_collector",
			Severity:  sev,
			Target:    target,
			Entry:     entry,
			Indicator: cat + "-collector",
			Detail:    "embedded " + cat + " module exhibits encrypted/high-entropy or device-collector profile",
		})
	}
}

func shannonEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	var freq [256]int
	for _, b := range data {
		freq[b]++
	}
	total := float64(len(data))
	var h float64
	for _, c := range freq {
		if c == 0 {
			continue
		}
		p := float64(c) / total
		h -= p * math.Log2(p)
	}
	return h
}

func isBase64Byte(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '+' || b == '/' || b == '='
}

func looksOpaqueBinary(data []byte) bool {
	probe := data
	if len(probe) > 2048 {
		probe = probe[:2048]
	}
	nul := 0
	for _, b := range probe {
		if b == 0 {
			nul++
		}
	}
	return nul > 0
}

func lineNumberAt(data []byte, idx int) int {
	if idx <= 0 {
		return 1
	}
	if idx > len(data) {
		idx = len(data)
	}
	return 1 + bytes.Count(data[:idx], []byte{'\n'})
}
