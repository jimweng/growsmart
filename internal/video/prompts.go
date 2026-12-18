package video

import _ "embed"

// Change the version whenever the matching prompt changes: it decides which
// stored analyses `video-worker reclassify` redoes.
const (
	SummaryPromptVersion  = "summarize-v1"
	ClassifyPromptVersion = "classify-v1"
)

//go:embed prompts/summarize.md
var summarizePrompt string

//go:embed prompts/classify-system.md
var classifySystem string

//go:embed prompts/classify-schema.json
var classifySchema string
