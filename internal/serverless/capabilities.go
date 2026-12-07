package serverless

// capabilityDescriptor mirrors the tgcloud project-layout descriptor served by
// GET /capabilities. The CLI falls back to an identical built-in baseline when
// this endpoint is unavailable or malformed, so these values are the canonical
// layout rather than a server preference.
type capabilityDescriptor struct {
	ProjectSchemaVersion int                  `json:"project_schema_version"`
	Directories          []capabilityDir      `json:"directories"`
	RootFiles            []capabilityRootFile `json:"root_files"`
	Scaffold             []string             `json:"scaffold"`
}

type capabilityDir struct {
	Name     string `json:"name"`
	Nested   bool   `json:"nested"`
	Synced   bool   `json:"synced"`
	Runnable bool   `json:"runnable"`
}

type capabilityRootFile struct {
	Name      string `json:"name"`
	Singleton bool   `json:"singleton"`
}

func capabilities() capabilityDescriptor {
	return capabilityDescriptor{
		ProjectSchemaVersion: 1,
		Directories: []capabilityDir{
			{Name: "lib", Nested: true, Synced: true, Runnable: false},
			{Name: "handlers", Nested: false, Synced: true, Runnable: true},
			{Name: "endpoints", Nested: false, Synced: true, Runnable: true},
		},
		RootFiles: []capabilityRootFile{{Name: "schema.js", Singleton: true}},
		Scaffold: []string{
			"schema.js",
			"lib/",
			"handlers/",
			"handlers/message.js",
			"AGENTS.md",
			"docs/",
			"docs/tgcloud-sdk.md",
		},
	}
}
