package reconcile

import "github.com/altrace-ai/rashomon/v2/internal/graph"

const (
	// MaxBundleBytes bounds total archive/config bytes read during ingestion.
	MaxBundleBytes = 32 << 20
	// MaxEntryBytes bounds a single YAML/config entry.
	MaxEntryBytes = 1 << 20
	// MaxEntries bounds the number of files or tar entries processed.
	MaxEntries = 4096
	// MaxKeysPerTenant bounds flattened keys extracted from one tenant config.
	MaxKeysPerTenant = 4096
	// MaxParseDepth bounds nesting depth inside YAML/JSON config parsers.
	MaxParseDepth = 64
	// MaxKeyBytes bounds the byte length of any single flattened config key.
	MaxKeyBytes = 4096

	// WilsonZ95 is the 97.5th percentile of the standard normal distribution (95% two-sided CI).
	WilsonZ95 = 1.959963984540054
)

// Upstream statuses for 2-hop resolved bindings.
const (
	StatusResolvedInGraph    = "resolved_in_graph"
	StatusUnresolvedUpstream = "unresolved_upstream"
	StatusConfigOnly         = "config_only"
)

// Options configures a reconciliation run.
type Options struct {
	ConfigsPath string
	RepoRoot    string
	ExtraRepos  []string
	View        graph.View
	Rev         graph.Rev
}

// ConfigEntry is one flattened key-value pair from a tenant config file.
type ConfigEntry struct {
	Key        string `json:"key"`
	Value      string `json:"value"`
	Kind       string `json:"kind,omitempty"`        // s3, ddb, sql, table, or ""
	Template   string `json:"template,omitempty"`    // canonicalized template
	ContractID string `json:"contract_id,omitempty"` // contract:{s3,ddb,sql,table}:<template>
	Region     string `json:"region,omitempty"`      // AWS region when specified (e.g. DDB ARN)
	Account    string `json:"account,omitempty"`     // AWS account ID when specified (e.g. DDB ARN)
	Redacted   bool   `json:"redacted,omitempty"`    // true if secret-shaped value was redacted
}

// TenantConfig holds all entries parsed for one tenant configuration document.
type TenantConfig struct {
	Tenant         string        `json:"tenant"`
	TenantMismatch string        `json:"tenant_mismatch,omitempty"`
	Source         string        `json:"source"`
	Entries        []ConfigEntry `json:"entries"`
	byKey          map[string]ConfigEntry
	inferred       bool
}

// SkippedFile records a config file that could not be parsed or was truncated.
type SkippedFile struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// Lookup finds an entry by exact key or separator-normalized key (. vs _).
func (tc TenantConfig) Lookup(key string) (ConfigEntry, bool) {
	if e, ok := tc.byKey[key]; ok {
		return e, true
	}
	norm := normalizeConfigKey(key)
	for k, e := range tc.byKey {
		if normalizeConfigKey(k) == norm {
			return e, true
		}
	}
	return ConfigEntry{}, false
}

// Binding is one 2-hop resolution: Code -> contract:cfg:<key> -> contract:{s3,ddb,sql,table}:<template>.
type Binding struct {
	SourceNode     graph.ID   `json:"source_node,omitempty"`
	EdgePred       graph.Pred `json:"edge_pred,omitempty"`
	ConfigContract graph.ID   `json:"config_contract"`
	ConfigKey      string     `json:"config_key"`
	Tenant         string     `json:"tenant"`
	RawValue       string     `json:"-"`
	TargetKind     string     `json:"target_kind"`
	TargetTemplate string     `json:"target_template"`
	TargetContract graph.ID   `json:"target_contract"`
	Status         string     `json:"status"`
	UpstreamNodes  []graph.ID `json:"upstream_nodes,omitempty"`
}

// UpstreamDiscovery records a resource target resolved from tenant configs that
// has no upstream producer/exposer/writer/migrator in the local graph.
type UpstreamDiscovery struct {
	ConfigKey      string     `json:"config_key"`
	TargetKind     string     `json:"target_kind"`
	TargetTemplate string     `json:"target_template"`
	TargetContract graph.ID   `json:"target_contract"`
	Reason         string     `json:"reason"`
	Tenants        []string   `json:"tenants"`
	ReferencedBy   []graph.ID `json:"referenced_by,omitempty"`
}

// WilsonInterval is a 95% Wilson score confidence interval on [0, 1].
type WilsonInterval struct {
	Proportion float64 `json:"proportion"`
	Lower      float64 `json:"lower_95"`
	Upper      float64 `json:"upper_95"`
}

// OutlierCandidate represents one distinct normalized value for a config key across tenants.
type OutlierCandidate struct {
	Value     string         `json:"value"`
	Count     int            `json:"count"`
	Total     int            `json:"total"`
	Wilson    WilsonInterval `json:"wilson"`
	IsOutlier bool           `json:"is_outlier"`
	Tenants   []string       `json:"tenants"`
}

// OutlierGroup summarizes value distribution and 95% Wilson drift for one config key.
type OutlierGroup struct {
	ConfigKey     string             `json:"config_key"`
	TargetKind    string             `json:"target_kind,omitempty"`
	TotalTenants  int                `json:"total_tenants"`
	MajorityValue string             `json:"majority_value"`
	MajorityCount int                `json:"majority_count"`
	HasOutliers   bool               `json:"has_outliers"`
	Candidates    []OutlierCandidate `json:"candidates"`
}

// RepoABI summarizes runtime, Spark, ABI, and AMI pins for one repository.
type RepoABI struct {
	Name          string            `json:"name"`
	Path          string            `json:"path"`
	Runtimes      map[string]string `json:"runtimes,omitempty"`
	JVMMaxMajor   uint16            `json:"jvm_max_major,omitempty"`
	JVMMaxVersion string            `json:"jvm_max_version,omitempty"`
	SparkVersion  string            `json:"spark_version,omitempty"`
	GLIBCRequired string            `json:"glibc_required,omitempty"`
	AMI           string            `json:"ami,omitempty"`
	BaseImage     string            `json:"base_image,omitempty"`
	PreflightNote string            `json:"preflight_note,omitempty"`
	Disagreements []string          `json:"disagreements,omitempty"`
	Truncated     bool              `json:"truncated,omitempty"`
}

// FleetDrift records cross-repo version or ABI divergence on one dimension.
type FleetDrift struct {
	Dimension string              `json:"dimension"`
	Values    map[string][]string `json:"values"` // value -> repo names
}

// FleetMatrix summarizes cross-repo runtime/Spark/ABI/AMI alignment.
type FleetMatrix struct {
	Repos    []RepoABI    `json:"repos"`
	Drifts   []FleetDrift `json:"drifts,omitempty"`
	Warnings []string     `json:"warnings,omitempty"`
}

// Summary holds top-level counts for quick machine/human inspection.
type Summary struct {
	Tenants            int `json:"tenants"`
	Bindings           int `json:"bindings"`
	ResolvedInGraph    int `json:"resolved_in_graph"`
	UnresolvedUpstream int `json:"unresolved_upstream"`
	OutlierGroups      int `json:"outlier_groups"`
	OutlierTenants     int `json:"outlier_tenants"`
	FleetRepos         int `json:"fleet_repos"`
	FleetDrifts        int `json:"fleet_drifts"`
	SkippedFiles       int `json:"skipped_files,omitempty"`
}

// Report is the complete output of rashomon graph reconcile.
type Report struct {
	ConfigsPath        string              `json:"configs_path"`
	RepoRoot           string              `json:"repo_root,omitempty"`
	IndexStatus        string              `json:"index_status"`
	Summary            Summary             `json:"summary"`
	Tenants            []string            `json:"tenants"`
	Skipped            []SkippedFile       `json:"skipped,omitempty"`
	TenantMismatches   []string            `json:"tenant_mismatches,omitempty"`
	Bindings           []Binding           `json:"bindings"`
	UnresolvedUpstream []UpstreamDiscovery `json:"unresolved_upstream"`
	Outliers           []OutlierGroup      `json:"outliers"`
	Fleet              FleetMatrix         `json:"fleet"`
}
