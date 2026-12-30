{{- define "bridge.image" -}}
{{- $image := .Values.image -}}
{{- $repo := required "set image.repository to the published image repository" $image.repository -}}
{{- if $image.digest -}}
{{ printf "%s@%s" $repo $image.digest }}
{{- else -}}
{{ printf "%s:%s" $repo (default .Chart.AppVersion $image.tag) }}
{{- end -}}
{{- end -}}
