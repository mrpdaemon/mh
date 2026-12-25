{{if and .Layers .Layers.Replacement -}}
The user's own instructions replace mh's, and aren't split into phases.{{if .PhaseOnly}} There's nothing more to load for this phase: `mh role coordinator` prints them all.{{else}} These are all of them, whatever the phase.{{end}}
{{- else if .PhaseWarning -}}
**Warning:** mh can't tell the task's phase: {{.PhaseWarning}}. These are your core instructions and those for every phase. Fix `progress.md` before anything else.
{{- else if eq .Phase "all" -}}
These are your core instructions and those for every phase. `mh role coordinator --phase <phase>` prints one phase's.
{{- else if .PhaseOnly -}}
These are your instructions for the `{{.Phase}}` phase, on top of the core ones. `mh role coordinator` prints the core with the current phase's, and `mh role coordinator --phase <phase>|all` prints others.
{{- else -}}
These are your core instructions and those for the `{{.Phase}}` phase. `mh role coordinator --phase <phase>|all` prints others.
{{- end}}
