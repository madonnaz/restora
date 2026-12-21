{{- define "restora.name" -}}
{{- printf "%s-restora" .Release.Name | trunc 54 | trimSuffix "-" -}}
{{- end -}}

{{- define "restora.sa" -}}
{{- default (printf "%s-runner" (include "restora.name" .)) .Values.runnerServiceAccount.name -}}
{{- end -}}

{{- define "restora.labels" -}}
app.kubernetes.io/name: restora
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "restora.namespaces" -}}
{{- if eq .Values.watch.mode "Cluster" -}}
*
{{- else if eq .Values.watch.mode "Namespaces" -}}
{{- if not .Values.watch.namespaces }}{{ fail "watch.namespaces must be nonempty" }}{{ end -}}
{{- range .Values.watch.namespaces }}
{{- if or (gt (len .) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" .)) }}{{ fail "invalid namespace" }}{{ end }}
{{- end }}
{{- join "," (uniq .Values.watch.namespaces) -}}
{{- else if eq .Values.watch.mode "Single" -}}
{{ .Release.Namespace }}
{{- else }}{{ fail "watch.mode must be Single, Namespaces or Cluster" }}
{{- end }}
{{- end }}
