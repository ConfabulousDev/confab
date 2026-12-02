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
allowed-tools: Bash(confab skills show *), Bash(confab retro *), Read, Glob
---

Run this command and follow the instructions it prints:

` + "```bash" + `
confab skills show retro {{.Flags}}
` + "```" + `

The arguments for those instructions are: $ARGUMENTS
`))

// retroPayload is the full /retro instructions printed by
// `confab skills show retro`. Only the local raw transcript hint differs by
// provider: Codex points at its rollouts, everyone else at the Claude
// projects glob.
var retroPayload = template.Must(template.New("retro-payload").Parse(`The user wants to retrospect on a session — review what happened, extract
learnings, identify patterns, or critique the approach.

Parse "$ARGUMENTS": the first whitespace-delimited token is the session ID,
everything after it is the user's question or focus area (may be empty).

1. Fetch the condensed transcript and write output files. Pick a stable
   output directory with a timestamp so repeated retros don't overwrite
   each other, and reuse it for retries:

` + "```bash" + `
RETRO_DIR="/tmp/retro-$(date +%s)"
confab retro {{.Flags}} --output-dir "$RETRO_DIR" <session-id>
` + "```" + `

   This writes two files (response.json and transcript.xml) to the output
   directory and prints only their paths (on stderr) — use those for later
   Read calls.

2. Read response.json for the session metadata (title, cost, analytics,
   smart recap). Its "transcript" field duplicates transcript.xml, so don't
   read it there. Note the "external_id" field. Search for a local
{{- if .IsCodex}}
   raw Codex rollout that may contain richer data (full tool outputs,
   reasoning events, and subagent metadata):

` + "```" + `
Glob: ~/.codex/sessions/**/rollout-*<external_id>.jsonl
` + "```" + `
{{- else}}
   raw transcript that may contain richer data (full tool outputs, thinking
   blocks):

` + "```" + `
Glob: ~/.claude/projects/**/<external_id>.jsonl
` + "```" + `
{{- end}}

   If found, keep the path for later — you can Read specific sections for
   deeper analysis. If not found, proceed with the condensed transcript only.

3. Present a conversational summary of the session — what it was about, what
   happened, key outcomes — weaving in metadata (duration, cost, model) naturally.

4. If the user provided a question or focus area, answer it. Otherwise, engage
   in open-ended discussion about the session.

For deeper dives into specific moments, Read transcript.xml or the local raw
{{if .IsCodex}}rollout{{else}}transcript{{end}} if available. The condensed transcript is good for overview; the
raw JSONL has the full detail.
`))
