{{- define "kaio-server.labels" -}}
app.kubernetes.io/name: kaio-server
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: kaio
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end -}}

{{- define "kaio-server.selector" -}}
app.kubernetes.io/name: kaio-server
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "kaio-server.image" -}}
{{- if not (contains "@sha256:" .Values.image.ref) -}}
{{- fail "image.ref must be a reference by digest (repository@sha256:...)" -}}
{{- end -}}
{{- .Values.image.ref -}}
{{- end -}}
