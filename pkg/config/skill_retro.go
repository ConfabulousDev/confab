// ABOUTME: The /retro bundled skill: the installed SKILL.md stub and the full instructions
// ABOUTME: (payload) that `confab skills show retro` prints, both rendered per provider and config dir.
package config

import "text/template"

const retroSkillName = "retro"

// retroStub is the SKILL.md installed for the /retro slash command. It only
// tells the agent to fetch the instructions from the binary, so they update
// with confab instead of with the installed file. Its flags (--provider, plus
// --config-dir for claude-code) are passed through into the payload's
// commands, so /retro fetches from the install dir's backend binding.
var retroStub = template.Must(template.New("retro-stub").Parse(`---
name: retro
description: Review and discuss a session transcript
disable-model-invocation: true
argument-hint: <session-id> [optional question or focus]
allowed-tools: Bash(confab skills show *), Bash(confab retro *), Bash(confab session download *), Read, Glob
---

Run this command and follow the instructions it prints:

` + "```bash" + `
confab skills show retro {{.Flags}}
` + "```" + `

The arguments for those instructions are: $ARGUMENTS
`))

// retroPayload is the full /retro instructions printed by
// `confab skills show retro`. The fetch and the raw download carry the
// target's flags, so both read the stub's backend binding. Claude and Codex
// also get a local raw-transcript glob rooted at their state dir (RawGlob);
// Cursor and OpenCode go straight to the download.
var retroPayload = template.Must(template.New("retro-payload").Parse(`The user wants to retrospect on a session — review what happened, extract
learnings, identify patterns, or critique the approach.

These instructions came with the arguments /retro was invoked with: the first
whitespace-delimited token is the session ID, and everything after it is the
user's question or focus area (it may be empty).

1. Fetch the session:

` + "```bash" + `
confab retro {{.Flags}} <session-id>
` + "```" + `

   This writes two files, response.json and transcript.xml, to a new
   temporary directory and prints their paths on stderr; nothing is printed
   on stdout. Use those paths for later Read calls. Below, <retro-dir> means
   the directory they are in.

2. Read response.json. It holds only the session metadata: title, repo and
   branch, cost, analytics, and the smart recap if the backend has already
   generated one. Note its "external_id" field.
{{- with .RawGlob}}

   Then look for the local raw {{if $.IsCodex}}Codex rollout{{else}}transcript{{end}}, which adds the tool inputs
   and outputs:

` + "```" + `
Glob: {{.}}
` + "```" + `

   If found, keep its path for deeper dives.
{{- end}}

3. Present a conversational summary of the session — what it was about, what
   happened, key outcomes — weaving in metadata (duration, cost, model) naturally.

4. If the user provided a question or focus area, answer it. Otherwise, engage
   in open-ended discussion about the session.

For deeper dives, Read transcript.xml in sections (it can be large). It is the
condensed transcript: user and assistant messages in full, including thinking,
but tools only by name and success or error status, without their inputs or
outputs.

{{if .RawGlob -}}
When you need tool inputs or outputs, Read the relevant sections of the local
raw {{if .IsCodex}}rollout{{else}}transcript{{end}} if you found one. Otherwise, download the raw files (the
main transcript and any subagent transcripts):
{{- else -}}
When you need tool inputs or outputs, download the raw files (the main
transcript and any subagent transcripts):
{{- end}}

` + "```bash" + `
confab session download {{.Flags}} --output-dir <retro-dir>/raw <session-id>
` + "```" + `

Then Read the relevant sections of the files it writes there (may be in subdirectories).
`))
