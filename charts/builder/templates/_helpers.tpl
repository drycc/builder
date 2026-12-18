{{- define "builder.envs" }}
env:
- name: "HEALTH_SERVER_PORT"
  value: "8092"
- name: "EXTERNAL_PORT"
  value: "2223"
{{- if (.Values.valkeyUrl) }}
- name: DRYCC_VALKEY_URL
  value: "{{ .Values.valkeyUrl }}"
{{- else }}
- name: DRYCC_VALKEY_USERNAME
  valueFrom:
    secretKeyRef:
      name: valkey-creds
      key: username
- name: DRYCC_VALKEY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: valkey-creds
      key: password
- name: DRYCC_VALKEY_URL
  value: "redis://$(DRYCC_VALKEY_USERNAME):$(DRYCC_VALKEY_PASSWORD)@drycc-valkey:16379/3"
{{- end }}
# Set GIT_LOCK_TIMEOUT to number of minutes you want to wait to git push again to the same repository
- name: "GIT_LOCK_TIMEOUT"
  value: "30"
- name: "DRYCC_DEBUG"
  value: "false"
- name: "POD_NAMESPACE"
  valueFrom:
    fieldRef:
      fieldPath: metadata.namespace
- name: "DRYCC_CONTROLLER_URL"
  value: http://drycc-controller-api
{{- if .Values.passport.enabled }}
- name: "DRYCC_PASSPORT_URL"
  value: https://drycc-passport.{{ .Values.global.platformDomain }}
- name: DRYCC_PASSPORT_KEY
  valueFrom:
    secretKeyRef:
      name: passport-creds
      key: drycc-passport-builder-key
- name: DRYCC_PASSPORT_SECRET
  valueFrom:
    secretKeyRef:
      name: passport-creds
      key: drycc-passport-builder-secret
- name: DRYCC_PASSPORT_SCOPES
  valueFrom:
    secretKeyRef:
      name: passport-creds
      key: drycc-passport-builder-scopes
{{- else if .Values.passportUrl }}
- name: DRYCC_PASSPORT_URL
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: passport-url
- name: DRYCC_PASSPORT_KEY
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: passport-key
- name: DRYCC_PASSPORT_SECRET
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: passport-secret
- name: DRYCC_PASSPORT_SCOPES
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: passport-scopes
{{- end }}
{{- if (.Values.storageEndpoint) }}
- name: "DRYCC_STORAGE_BUCKET"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-bucket
- name: "DRYCC_STORAGE_ENDPOINT"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-endpoint
- name: "DRYCC_STORAGE_ACCESSKEY"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-accesskey
- name: "DRYCC_STORAGE_SECRETKEY"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-secretkey
- name: "DRYCC_STORAGE_PATH_STYLE"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-path-style
{{- else if .Values.storage.enabled  }}
- name: "DRYCC_STORAGE_BUCKET"
  value: "builder"
- name: "DRYCC_STORAGE_ENDPOINT"
  value: http://drycc-storage:9000
- name: "DRYCC_STORAGE_ACCESSKEY"
  valueFrom:
    secretKeyRef:
      name: storage-creds
      key: accesskey
- name: "DRYCC_STORAGE_SECRETKEY"
  valueFrom:
    secretKeyRef:
      name: storage-creds
      key: secretkey
- name: "DRYCC_STORAGE_PATH_STYLE"
  value: "true"
{{- end }}
- name: "DRYCC_REGISTRY_LOCATION"
  value: {{ ternary "on-cluster" "off-cluster" .Values.registry.enabled }}
{{- if (.Values.registryHost) }}
- name: "DRYCC_REGISTRY_HOST"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-host
- name: "DRYCC_REGISTRY_USERNAME"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-username
- name: "DRYCC_REGISTRY_PASSWORD"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-password
- name: "DRYCC_REGISTRY_ORGANIZATION"
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-organization
{{- else if .Values.registry.enabled  }}
- name: "DRYCC_REGISTRY_HOST"
  value: drycc-registry:5000
- name: "DRYCC_REGISTRY_PROXY_HOST"
  value: {{ print "127.0.0.1"  ":" .Values.registry.proxy.port }}
- name: "DRYCC_REGISTRY_USERNAME"
  valueFrom:
    secretKeyRef:
      name: registry-secret
      key: username
- name: "DRYCC_REGISTRY_PASSWORD"
  valueFrom:
    secretKeyRef:
      name: registry-secret
      key: password
{{- end }}

{{- end }}

{{- define "builder.imagebuilderStorageEnvs" }}
{{- if .Values.storageEndpoint }}
- name: DRYCC_STORAGE_BUCKET
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-bucket
- name: DRYCC_STORAGE_ENDPOINT
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-endpoint
- name: DRYCC_STORAGE_ACCESSKEY
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-accesskey
- name: DRYCC_STORAGE_SECRETKEY
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-secretkey
- name: DRYCC_STORAGE_PATH_STYLE
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: storage-path-style
{{- else if .Values.storage.enabled }}
- name: DRYCC_STORAGE_BUCKET
  value: "builder"
- name: DRYCC_STORAGE_ENDPOINT
  value: "http://drycc-storage:9000"
- name: DRYCC_STORAGE_ACCESSKEY
  valueFrom:
    secretKeyRef:
      name: storage-creds
      key: accesskey
- name: DRYCC_STORAGE_SECRETKEY
  valueFrom:
    secretKeyRef:
      name: storage-creds
      key: secretkey
- name: DRYCC_STORAGE_PATH_STYLE
  value: "true"
{{- end }}
{{- end }}

{{- define "builder.imagebuilderRegistryEnvs" }}
- name: DRYCC_REGISTRY_LOCATION
  value: {{ ternary "on-cluster" "off-cluster" .Values.registry.enabled | quote }}
{{- if .Values.registryHost }}
- name: DRYCC_REGISTRY_HOST
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-host
- name: DRYCC_REGISTRY_USERNAME
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-username
- name: DRYCC_REGISTRY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: builder-secret
      key: registry-password
{{- else if .Values.registry.enabled }}
- name: DRYCC_REGISTRY_HOST
  value: drycc-registry:5000
- name: DRYCC_REGISTRY_USERNAME
  valueFrom:
    secretKeyRef:
      name: registry-secret
      key: username
- name: DRYCC_REGISTRY_PASSWORD
  valueFrom:
    secretKeyRef:
      name: registry-secret
      key: password
{{- end }}
{{- end }}

{{- define "builder.validateImagebuilderJobTemplate" }}
{{- $job := fromYaml . }}
{{- $initContainers := dig "spec" "template" "spec" "initContainers" (list) $job }}
{{- $containers := dig "spec" "template" "spec" "containers" (list) $job }}
{{- if or (ne (len $initContainers) 2) (ne (len $containers) 1) }}
{{- fail "config.jobTemplate requires two init containers and one main container; legacy single-container templates are not supported" }}
{{- end }}
{{- end }}

{{/*
Self-signed platform TLS: the builder exchanges service tokens with Passport's
external hostname, so it must trust the platform certificate. The bundle merges
the image's public CA store with the platform certificate because
SSL_CERT_FILE selects the file the Go TLS stack loads. ACME certificates are
publicly trusted, so nothing is injected in that mode.
*/}}
{{- define "builder.caEnv" }}
{{- if eq .Values.global.certificateIssuer "selfSigned" }}
- name: SSL_CERT_FILE
  value: /ca-bundle/drycc-ca.crt
{{- end }}
{{- end }}

{{- define "builder.caInitContainer" }}
{{- if eq .Values.global.certificateIssuer "selfSigned" }}
- name: drycc-builder-ca-bundle
  image: {{ .Values.imageRegistry }}/{{ .Values.imageOrg }}/builder:{{ .Values.imageTag }}
  imagePullPolicy: {{ .Values.imagePullPolicy }}
  command:
  - sh
  - -c
  - cat /etc/ssl/certs/ca-certificates.crt /certs/tls.crt > /ca-bundle/drycc-ca.crt
  volumeMounts:
  - name: drycc-tls
    mountPath: /certs
    readOnly: true
  - name: ca-bundle
    mountPath: /ca-bundle
{{- end }}
{{- end }}

{{- define "builder.caVolumeMounts" }}
{{- if eq .Values.global.certificateIssuer "selfSigned" }}
- name: ca-bundle
  mountPath: /ca-bundle
  readOnly: true
{{- end }}
{{- end }}

{{- define "builder.caVolumes" }}
{{- if eq .Values.global.certificateIssuer "selfSigned" }}
- name: drycc-tls
  secret:
    secretName: drycc-tls
- name: ca-bundle
  emptyDir: {}
{{- end }}
{{- end }}
