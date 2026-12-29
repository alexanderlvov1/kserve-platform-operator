{{- define "kserve-platform-operator.fullname" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "kserve-platform-operator.labels" -}}
app.kubernetes.io/name: kserve-platform-operator
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}

{{- define "kserve-platform-operator.selectorLabels" -}}
control-plane: controller-manager
app.kubernetes.io/name: kserve-platform-operator
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
