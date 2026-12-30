{{- if .Tracker.Mixed}} The task has the config's tracker `{{.Tracker.Name}}`, since its repos' trackers differ ({{range $i, $name := .Tracker.Mixed}}{{if $i}}, {{end}}`{{$name}}`{{end}}). If the user wants another one for it, `mh task tracker --use <name>` sets it.
{{- else if eq .Tracker.From "repos"}} The task has the config's tracker `{{.Tracker.Name}}`, which all of its repos name.
{{- else if eq .Tracker.From "task"}} The task has the config's tracker `{{.Tracker.Name}}`, chosen for it.
{{- end}}
{{- with .OtherTrackers}}
- **Other trackers** in the config:
{{- range .}}
  - `{{.Name}}`: `{{.Kind}}`{{if eq .Kind "github"}}, {{with .DefaultRepo}}default repo `{{.}}`{{else}}no default repo{{end}}{{else}}{{with .DefaultTeam}}, default team `{{.}}`{{end}}; issue IDs match `{{.IDPattern}}`{{with .URLTemplate}}; issue URLs look like `{{.}}`{{end}}{{end}}
{{- end}}
{{- end -}}
