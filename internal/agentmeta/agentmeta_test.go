package agentmeta

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

func floatPtr(v float64) *float64 { return &v }

func TestProvenanceValid(t *testing.T) {
	for _, p := range []Provenance{ProvenanceServerVerified, ProvenanceClientDeclared} {
		if !p.Valid() {
			t.Fatalf("Provenance(%q).Valid() = false", p)
		}
	}
	for _, p := range []Provenance{"", "server", "client", "SERVER_VERIFIED", " client_declared ", "unknown"} {
		if p.Valid() {
			t.Fatalf("Provenance(%q).Valid() = true", p)
		}
	}
	if ProvenanceServerVerified != "server_verified" || ProvenanceClientDeclared != "client_declared" {
		t.Fatalf("unexpected provenance constant values")
	}
}

func TestNormalizeExecutionMode(t *testing.T) {
	cases := []struct {
		raw  string
		want ExecutionMode
	}{
		{"auto", ModeAuto},
		{" AUTO ", ModeAuto},
		{"\tAuto\n", ModeAuto},
		{"turbo", ModeTurbo},
		{"TuRbO", ModeTurbo},
		{" turbo ", ModeTurbo},
		{"interactive", ModeInteractive},
		{"INTERACTIVE", ModeInteractive},
		{"manual", ModeInteractive},
		{" MANUAL ", ModeInteractive},
		{"default", ModeInteractive},
		{"confirm", ModeInteractive},
		{"confirmable", ModeInteractive},
		{" Confirmable ", ModeInteractive},
		{"", ModeUnknown},
		{"   ", ModeUnknown},
		{"unknown", ModeUnknown},
		{"UNKNOWN", ModeUnknown},
		{"yolo", ModeUnknown},
		{"auto mode", ModeUnknown},
		{"autonomous", ModeUnknown},
	}
	for _, tc := range cases {
		if got := NormalizeExecutionMode(tc.raw); got != tc.want {
			t.Fatalf("NormalizeExecutionMode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestIsAutonomous(t *testing.T) {
	autonomous := []ExecutionMode{ModeAuto, ModeTurbo}
	for _, mode := range autonomous {
		if !IsAutonomous(mode) {
			t.Fatalf("IsAutonomous(%q) = false, want true", mode)
		}
	}
	notAutonomous := []ExecutionMode{ModeInteractive, ModeUnknown, "", "AUTO", "Turbo", "bogus"}
	for _, mode := range notAutonomous {
		if IsAutonomous(mode) {
			t.Fatalf("IsAutonomous(%q) = true, want false", mode)
		}
	}
}

func TestValidateMinimalAndNormalization(t *testing.T) {
	minimal := AgentParameters{Provider: "anthropic", Model: "claude"}
	if err := minimal.Validate(); err != nil {
		t.Fatalf("minimal params rejected: %v", err)
	}
	norm := minimal.Normalize()
	if norm.ExecutionMode != ModeUnknown || norm.IsAutonomous() {
		t.Fatalf("empty mode normalized to %q autonomous=%v, want unknown false", norm.ExecutionMode, norm.IsAutonomous())
	}
	if norm.Metadata != nil || norm.Temperature != nil || norm.TopP != nil {
		t.Fatalf("normalize must preserve nil maps and pointers")
	}

	if minimal.Provider != "anthropic" {
		t.Fatalf("Validate mutated original provider")
	}

	full := AgentParameters{
		Provider:         "  anthropic ",
		Model:            " claude ",
		ModelVersion:     " 4.1 ",
		ReasoningMode:    " extended ",
		ReasoningEffort:  " HIGH ",
		Temperature:      floatPtr(0.7),
		TopP:             floatPtr(0.9),
		Harness:          " claude-code ",
		HarnessVersion:   " 1.0 ",
		ClientVersion:    " 2.0 ",
		PromptTemplateID: " tpl_1 ",
		SessionID:        " ses_1 ",
		RunID:            " run_1 ",
		ExecutionMode:    " AUTO ",
		Metadata:         map[string]string{"k": " v "},
	}
	if err := full.Validate(); err != nil {
		t.Fatalf("full params rejected: %v", err)
	}
	got := full.Normalize()
	want := AgentParameters{
		Provider:         "anthropic",
		Model:            "claude",
		ModelVersion:     "4.1",
		ReasoningMode:    "extended",
		ReasoningEffort:  "HIGH",
		Temperature:      floatPtr(0.7),
		TopP:             floatPtr(0.9),
		Harness:          "claude-code",
		HarnessVersion:   "1.0",
		ClientVersion:    "2.0",
		PromptTemplateID: "tpl_1",
		SessionID:        "ses_1",
		RunID:            "run_1",
		ExecutionMode:    ModeAuto,
		Metadata:         map[string]string{"k": " v "},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Normalize = %#v, want %#v", got, want)
	}
	if !got.IsAutonomous() {
		t.Fatalf("normalized auto params not autonomous")
	}
	// Original remains untouched.
	if full.Provider != "  anthropic " || full.ExecutionMode != " AUTO " || full.Temperature == got.Temperature {
		t.Fatalf("Normalize mutated original or shared pointers")
	}
}

func TestValidateRequiredFields(t *testing.T) {
	cases := []struct {
		name string
		p    AgentParameters
		want string
	}{
		{"missing provider", AgentParameters{Model: "m"}, "provider"},
		{"blank provider", AgentParameters{Provider: "   ", Model: "m"}, "provider"},
		{"missing model", AgentParameters{Provider: "p"}, "model"},
		{"blank model", AgentParameters{Provider: "p", Model: "\t \t"}, "model"},
		{"provider too long", AgentParameters{Provider: strings.Repeat("p", MaxFieldLength+1), Model: "m"}, "provider"},
		{"model too long", AgentParameters{Provider: "p", Model: strings.Repeat("m", MaxFieldLength+1)}, "model"},
		{"provider padded too long", AgentParameters{Provider: " " + strings.Repeat("p", MaxFieldLength+1) + " ", Model: "m"}, "provider"},
	}
	for _, tc := range cases {
		err := tc.p.Validate()
		if err == nil {
			t.Fatalf("%s: Validate returned nil", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: error %q does not mention %q", tc.name, err, tc.want)
		}
	}

	ok := AgentParameters{
		Provider: " " + strings.Repeat("p", MaxFieldLength) + " ",
		Model:    strings.Repeat("m", MaxFieldLength),
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("max-length provider/model rejected: %v", err)
	}
}

func TestValidateOptionalFieldLengths(t *testing.T) {
	fields := []struct {
		name string
		set  func(*AgentParameters, string)
	}{
		{"model_version", func(p *AgentParameters, v string) { p.ModelVersion = v }},
		{"reasoning_mode", func(p *AgentParameters, v string) { p.ReasoningMode = v }},
		{"reasoning_effort", func(p *AgentParameters, v string) { p.ReasoningEffort = v }},
		{"harness", func(p *AgentParameters, v string) { p.Harness = v }},
		{"harness_version", func(p *AgentParameters, v string) { p.HarnessVersion = v }},
		{"client_version", func(p *AgentParameters, v string) { p.ClientVersion = v }},
		{"prompt_template_id", func(p *AgentParameters, v string) { p.PromptTemplateID = v }},
		{"session_id", func(p *AgentParameters, v string) { p.SessionID = v }},
		{"run_id", func(p *AgentParameters, v string) { p.RunID = v }},
	}
	for _, f := range fields {
		ok := AgentParameters{Provider: "p", Model: "m"}
		f.set(&ok, strings.Repeat("x", MaxFieldLength))
		if err := ok.Validate(); err != nil {
			t.Fatalf("%s at max length rejected: %v", f.name, err)
		}

		bad := AgentParameters{Provider: "p", Model: "m"}
		f.set(&bad, strings.Repeat("x", MaxFieldLength+1))
		err := bad.Validate()
		if err == nil {
			t.Fatalf("%s over max length accepted", f.name)
		}
		if !strings.Contains(err.Error(), f.name) {
			t.Fatalf("%s error %q does not name the field", f.name, err)
		}
	}
}

func TestValidateTemperature(t *testing.T) {
	cases := []struct {
		name  string
		value *float64
		valid bool
	}{
		{"nil", nil, true},
		{"zero", floatPtr(0), true},
		{"mid", floatPtr(0.7), true},
		{"upper bound", floatPtr(2), true},
		{"negative", floatPtr(-0.001), false},
		{"above upper", floatPtr(2.0001), false},
		{"NaN", floatPtr(math.NaN()), false},
		{"+Inf", floatPtr(math.Inf(1)), false},
		{"-Inf", floatPtr(math.Inf(-1)), false},
	}
	for _, tc := range cases {
		p := AgentParameters{Provider: "p", Model: "m", Temperature: tc.value}
		err := p.Validate()
		if tc.valid && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.valid {
			if err == nil {
				t.Fatalf("%s: expected validation error", tc.name)
			}
			if !strings.Contains(err.Error(), "temperature") {
				t.Fatalf("%s: error %q does not mention temperature", tc.name, err)
			}
		}
	}
}

func TestValidateTopP(t *testing.T) {
	cases := []struct {
		name  string
		value *float64
		valid bool
	}{
		{"nil", nil, true},
		{"tiny positive", floatPtr(1e-9), true},
		{"mid", floatPtr(0.95), true},
		{"upper bound", floatPtr(1), true},
		{"zero", floatPtr(0), false},
		{"negative zero", floatPtr(math.Copysign(0, -1)), false},
		{"negative", floatPtr(-0.1), false},
		{"above one", floatPtr(1.0001), false},
		{"NaN", floatPtr(math.NaN()), false},
		{"+Inf", floatPtr(math.Inf(1)), false},
		{"-Inf", floatPtr(math.Inf(-1)), false},
	}
	for _, tc := range cases {
		p := AgentParameters{Provider: "p", Model: "m", TopP: tc.value}
		err := p.Validate()
		if tc.valid && err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if !tc.valid {
			if err == nil {
				t.Fatalf("%s: expected validation error", tc.name)
			}
			if !strings.Contains(err.Error(), "top_p") {
				t.Fatalf("%s: error %q does not mention top_p", tc.name, err)
			}
		}
	}
}

func TestValidateExecutionModes(t *testing.T) {
	cases := []struct {
		raw        string
		want       ExecutionMode
		autonomous bool
	}{
		{"auto", ModeAuto, true},
		{" TURBO ", ModeTurbo, true},
		{"manual", ModeInteractive, false},
		{"default", ModeInteractive, false},
		{"confirm", ModeInteractive, false},
		{"confirmable", ModeInteractive, false},
		{"interactive", ModeInteractive, false},
		{"", ModeUnknown, false},
		{"  ", ModeUnknown, false},
		{"unknown", ModeUnknown, false},
		{"something-new", ModeUnknown, false},
	}
	for _, tc := range cases {
		p := AgentParameters{Provider: "p", Model: "m", ExecutionMode: ExecutionMode(tc.raw)}
		if err := p.Validate(); err != nil {
			t.Fatalf("mode %q rejected: %v", tc.raw, err)
		}
		norm := p.Normalize()
		if norm.ExecutionMode != tc.want {
			t.Fatalf("mode %q normalized to %q, want %q", tc.raw, norm.ExecutionMode, tc.want)
		}
		if norm.IsAutonomous() != tc.autonomous {
			t.Fatalf("mode %q autonomous = %v, want %v", tc.raw, norm.IsAutonomous(), tc.autonomous)
		}
	}

	// Raw execution mode values are not normalized in place before IsAutonomous.
	raw := AgentParameters{Provider: "p", Model: "m", ExecutionMode: "AUTO"}
	if raw.IsAutonomous() {
		t.Fatalf("unnormalized AUTO must not be autonomous before normalization")
	}
}

func TestValidateRejectsControlCharacters(t *testing.T) {
	base := AgentParameters{Provider: "p", Model: "m"}
	withField := func(set func(*AgentParameters)) AgentParameters {
		p := base
		set(&p)
		return p
	}
	cases := []struct {
		name string
		p    AgentParameters
	}{
		{"provider trailing newline", withField(func(p *AgentParameters) { p.Provider = "openai\n" })},
		{"provider inner newline", withField(func(p *AgentParameters) { p.Provider = "open\nai" })},
		{"provider leading tab", withField(func(p *AgentParameters) { p.Provider = "\topenai" })},
		{"provider NUL", withField(func(p *AgentParameters) { p.Provider = "open\x00ai" })},
		{"model CR", withField(func(p *AgentParameters) { p.Model = "claude\r" })},
		{"model DEL", withField(func(p *AgentParameters) { p.Model = "claude\x7f" })},
		{"model version", withField(func(p *AgentParameters) { p.ModelVersion = "1.0\n" })},
		{"reasoning mode", withField(func(p *AgentParameters) { p.ReasoningMode = "high\t" })},
		{"reasoning effort", withField(func(p *AgentParameters) { p.ReasoningEffort = "high\x00" })},
		{"harness", withField(func(p *AgentParameters) { p.Harness = "h\nes" })},
		{"harness version", withField(func(p *AgentParameters) { p.HarnessVersion = "1\n" })},
		{"client version", withField(func(p *AgentParameters) { p.ClientVersion = "1\r\n" })},
		{"prompt template", withField(func(p *AgentParameters) { p.PromptTemplateID = "tpl\n" })},
		{"session id", withField(func(p *AgentParameters) { p.SessionID = "ses\t" })},
		{"run id", withField(func(p *AgentParameters) { p.RunID = "run\x1b" })},
		{"execution mode", withField(func(p *AgentParameters) { p.ExecutionMode = "auto\n" })},
		{"metadata key newline", withField(func(p *AgentParameters) { p.Metadata = map[string]string{"k\n": "v"} })},
		{"metadata key NUL", withField(func(p *AgentParameters) { p.Metadata = map[string]string{"k\x00": "v"} })},
		{"metadata value newline", withField(func(p *AgentParameters) { p.Metadata = map[string]string{"k": "line1\nline2"} })},
		{"metadata value tab", withField(func(p *AgentParameters) { p.Metadata = map[string]string{"k": "a\tb"} })},
	}
	for _, tc := range cases {
		if err := tc.p.Validate(); err == nil {
			t.Fatalf("%s: control character accepted", tc.name)
		}
	}
}

func TestValidateMetadataLimits(t *testing.T) {
	base := func(meta map[string]string) AgentParameters {
		return AgentParameters{Provider: "p", Model: "m", Metadata: meta}
	}

	maxEntries := make(map[string]string, MaxMetadataEntries)
	for i := 0; i < MaxMetadataEntries; i++ {
		maxEntries[string(rune('a'+i%26))+strings.Repeat("k", i)] = "v"
	}
	if len(maxEntries) != MaxMetadataEntries {
		t.Fatalf("fixture has %d entries", len(maxEntries))
	}
	if err := base(maxEntries).Validate(); err != nil {
		t.Fatalf("max entries rejected: %v", err)
	}

	tooMany := make(map[string]string, MaxMetadataEntries+1)
	for i := 0; i <= MaxMetadataEntries; i++ {
		tooMany[string(rune('a'+i%26))+strings.Repeat("k", i)] = "v"
	}
	if err := base(tooMany).Validate(); err == nil {
		t.Fatalf("more than %d metadata entries accepted", MaxMetadataEntries)
	}

	if err := base(map[string]string{strings.Repeat("k", MaxMetadataKeyLength): strings.Repeat("v", MaxMetadataValueLength)}).Validate(); err != nil {
		t.Fatalf("max key/value lengths rejected: %v", err)
	}
	if err := base(map[string]string{strings.Repeat("k", MaxMetadataKeyLength+1): "v"}).Validate(); err == nil {
		t.Fatalf("overlong metadata key accepted")
	}
	if err := base(map[string]string{"k": strings.Repeat("v", MaxMetadataValueLength+1)}).Validate(); err == nil {
		t.Fatalf("overlong metadata value accepted")
	}
	if err := base(map[string]string{"": "v"}).Validate(); err == nil {
		t.Fatalf("empty metadata key accepted")
	}
	if err := base(map[string]string{"   ": "v"}).Validate(); err == nil {
		t.Fatalf("blank metadata key accepted")
	}
	if err := base(map[string]string{"k": ""}).Validate(); err != nil {
		t.Fatalf("empty metadata value rejected: %v", err)
	}
	if err := base(nil).Validate(); err != nil {
		t.Fatalf("nil metadata rejected: %v", err)
	}
	if err := base(map[string]string{}).Validate(); err != nil {
		t.Fatalf("empty metadata rejected: %v", err)
	}
}

func TestCloneAndNormalizeIndependence(t *testing.T) {
	orig := AgentParameters{
		Provider:      " p ",
		Model:         " m ",
		Temperature:   floatPtr(0.5),
		TopP:          floatPtr(0.8),
		ExecutionMode: " manual ",
		Metadata:      map[string]string{"a": "1", "b": "2"},
	}
	clone := orig.Clone()
	if clone.Provider != " p " || clone.Model != " m " || clone.ExecutionMode != " manual " {
		t.Fatalf("Clone altered values: %#v", clone)
	}
	if clone.Temperature == orig.Temperature || clone.TopP == orig.TopP {
		t.Fatalf("Clone shared float pointers")
	}
	if clone.Temperature == nil || *clone.Temperature != 0.5 || clone.TopP == nil || *clone.TopP != 0.8 {
		t.Fatalf("Clone lost float values")
	}
	if &clone.Metadata == &orig.Metadata {
		t.Fatalf("map header shared")
	}

	norm := orig.Normalize()
	if norm.Provider != "p" || norm.Model != "m" || norm.ExecutionMode != ModeInteractive {
		t.Fatalf("Normalize values = %#v", norm)
	}
	if norm.Temperature == orig.Temperature || norm.TopP == orig.TopP {
		t.Fatalf("Normalize shared float pointers")
	}
	if norm.Temperature == nil || *norm.Temperature != 0.5 || norm.TopP == nil || *norm.TopP != 0.8 {
		t.Fatalf("Normalize lost float values")
	}

	// Mutating clones must not affect the original or each other.
	*norm.Temperature = 1.9
	*norm.TopP = 0.1
	norm.Metadata["a"] = "changed"
	norm.Metadata["c"] = "new"
	*clone.Temperature = 0
	clone.Metadata["b"] = "changed-clone"
	if *orig.Temperature != 0.5 || *orig.TopP != 0.8 {
		t.Fatalf("mutating normalized copies changed original floats")
	}
	if *clone.Temperature != 0 || *clone.TopP != 0.8 {
		t.Fatalf("normalize and clone shared float pointers")
	}
	if orig.Metadata["a"] != "1" || orig.Metadata["b"] != "2" {
		t.Fatalf("mutating normalized/cloned map changed original: %#v", orig.Metadata)
	}
	if _, exists := orig.Metadata["c"]; exists {
		t.Fatalf("normalize returned shared map")
	}
	if clone.Metadata["a"] != "1" || clone.Metadata["c"] != "" {
		t.Fatalf("clone and normalize shared map")
	}
	if orig.Provider != " p " || orig.ExecutionMode != " manual " {
		t.Fatalf("Normalize mutated original strings")
	}

	// Mutating the original must not affect an existing clone or normalized copy.
	orig.Metadata["d"] = "later"
	*orig.Temperature = 1.2
	orig.Metadata["a"] = "orig-changed"
	if _, exists := clone.Metadata["d"]; exists {
		t.Fatalf("clone shares map with original")
	}
	if _, exists := norm.Metadata["d"]; exists {
		t.Fatalf("normalized copy shares map with original")
	}
	if clone.Metadata["a"] != "1" || norm.Metadata["a"] != "changed" {
		t.Fatalf("original map mutation leaked into copy")
	}
	if *clone.Temperature != 0 || *norm.Temperature != 1.9 {
		t.Fatalf("original pointer mutation leaked into copy")
	}

	// Validate must not mutate the receiver even when input needs normalization.
	dirty := AgentParameters{
		Provider:      " p ",
		Model:         " m ",
		ExecutionMode: " AUTO ",
		Metadata:      map[string]string{"x": "y"},
	}
	if err := dirty.Validate(); err != nil {
		t.Fatalf("dirty Validate: %v", err)
	}
	if dirty.Provider != " p " || dirty.ExecutionMode != " AUTO " {
		t.Fatalf("Validate mutated receiver: %#v", dirty)
	}

	// Nil and empty metadata are preserved as distinct.
	if (AgentParameters{}).Clone().Metadata != nil || (AgentParameters{}).Normalize().Metadata != nil {
		t.Fatalf("nil metadata not preserved as nil")
	}
	empty := AgentParameters{Metadata: map[string]string{}}
	if c := empty.Clone(); c.Metadata == nil || len(c.Metadata) != 0 {
		t.Fatalf("empty metadata not cloned as empty non-nil map")
	}
	if c := empty.Normalize(); c.Metadata == nil || len(c.Metadata) != 0 {
		t.Fatalf("empty metadata not normalized as empty non-nil map")
	}
}

func TestJSONRoundTripAndKeys(t *testing.T) {
	params := AgentParameters{
		Provider:         "anthropic",
		Model:            "claude-sonnet",
		ModelVersion:     "4.5",
		ReasoningMode:    "extended",
		ReasoningEffort:  "high",
		Temperature:      floatPtr(0.4),
		TopP:             floatPtr(0.95),
		Harness:          "claude-code",
		HarnessVersion:   "1.2.3",
		ClientVersion:    "0.9.0",
		PromptTemplateID: "tpl_abc",
		SessionID:        "ses_123",
		RunID:            "run_456",
		ExecutionMode:    ModeTurbo,
		Metadata:         map[string]string{"region": "mx", "tier": "pro"},
	}

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("Unmarshal keys: %v", err)
	}
	wantKeys := []string{
		"provider",
		"model",
		"model_version",
		"reasoning_mode",
		"reasoning_effort",
		"temperature",
		"top_p",
		"harness",
		"harness_version",
		"client_version",
		"prompt_template_id",
		"session_id",
		"run_id",
		"execution_mode",
		"metadata",
	}
	if len(keys) != len(wantKeys) {
		t.Fatalf("JSON has %d keys, want %d: %s", len(keys), len(wantKeys), raw)
	}
	for _, key := range wantKeys {
		if _, ok := keys[key]; !ok {
			t.Fatalf("missing snake_case JSON key %q in %s", key, raw)
		}
	}
	for _, forbidden := range []string{"reasoning", "reasoning_trace", "chain_of_thought", "thoughts", "rationale"} {
		if _, ok := keys[forbidden]; ok {
			t.Fatalf("unexpected hidden reasoning key %q in %s", forbidden, raw)
		}
	}

	var decoded AgentParameters
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(decoded, params) {
		t.Fatalf("roundtrip mismatch:\n got %#v\nwant %#v", decoded, params)
	}
	if decoded.Temperature == params.Temperature || decoded.TopP == params.TopP {
		t.Fatalf("JSON roundtrip shared pointers unexpectedly")
	}
	if &decoded.Metadata == &params.Metadata {
		t.Fatalf("JSON roundtrip shared map unexpectedly")
	}
	if decoded.ExecutionMode != ModeTurbo || !decoded.IsAutonomous() {
		t.Fatalf("roundtrip lost execution mode")
	}
}
