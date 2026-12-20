package claudecli

// ModelOption is one entry of the `/model`-style picker shown in the web UI.
// The CLI has no command that lists models, so ARTEX owns this catalog.
//
// Verified by running the CLI: the aliases below resolve (haiku -> claude-haiku-5-5)
// and the full IDs are accepted; an unknown model fails with is_error and
// "unrecognized_model". NOT verified: which effort levels each model honors
// (the CLI accepted low and max on haiku without error but nothing shows whether
// it was applied), so Efforts lists every level the CLI documents. Descriptions
// are deliberately neutral placeholders; edit them freely.
type ModelOption struct {
	ID            string   `json:"id"`    // stored in llm_profiles.model; passed to --model
	Alias         string   `json:"alias"` // CLI alias, informational
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	Efforts       []string `json:"efforts"`        // allowed --effort values
	DefaultEffort string   `json:"default_effort"` // "" = leave to the CLI
	Recommended   bool     `json:"recommended"`
}

// EffortLevels are the documented `claude --effort` values.
var EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// builtinModels is the catalog compiled into ARTEX; Models() layers the
// operator's catalog file over it.
func builtinModels() []ModelOption {
	mk := func(id, alias, label, desc string, rec bool) ModelOption {
		return ModelOption{
			ID: id, Alias: alias, Label: label, Description: desc,
			Efforts: append([]string(nil), EffortLevels...), Recommended: rec,
		}
	}
	return []ModelOption{
		mk("claude-sonnet-5-5", "sonnet", "Sonnet 5.5", "Balanced default for most calls", true),
		mk("claude-opus-5-5", "opus", "Opus 5.5", "Opus family", false),
		mk("claude-fable-5-2", "fable", "Fable 5.2", "Fable family", false),
		// Fable 5.2 for accounts verified through a program such as the Cyber
		// Verification Program. Offered to every account; the CLI rejects it
		// with unrecognized_model / an access error when the login lacks access.
		mk("claude-mythos-5-2", "mythos", "Mythos 5.2", "Fable 5.2 for verified accounts (Cyber Verification Program)", false),
		mk("claude-haiku-5-5", "haiku", "Haiku 5.5", "Smallest and fastest; cheapest on the usage window", false),
	}
}

// ValidModel reports whether id is in the catalog. Profiles may still carry an
// ID outside it (new models); callers should treat a miss as a warning only.
func ValidModel(id string) bool {
	for _, m := range Models() {
		if m.ID == id || m.Alias == id {
			return true
		}
	}
	return false
}

// ValidEffort reports whether e is "" (unset) or a documented level.
func ValidEffort(e string) bool {
	if e == "" {
		return true
	}
	for _, x := range EffortLevels {
		if x == e {
			return true
		}
	}
	return false
}
