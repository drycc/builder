package gitreceive

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drycc/controller-sdk-go/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const validJobTemplate = `apiVersion: batch/v1
kind: Job
spec:
  activeDeadlineSeconds: 42
  ttlSecondsAfterFinished: 100
  template:
    spec:
      restartPolicy: Never
      nodeSelector:
        pool: worker
      initContainers:
        - name: drycc-imagebuilder-source
          command: ["init-stack"]
          args: ["/bin/sh", "-c", "exec /imagebuilder/prebuild /imagebuilder/fetch-source"]
          env:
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
                  name: storage-creds
                  key: accesskey
            - name: DRYCC_STORAGE_SECRETKEY
              valueFrom:
                secretKeyRef:
                  name: storage-creds
                  key: secretkey
            - name: DRYCC_STORAGE_PATH_STYLE
              value: "true"
          volumeMounts:
            - name: imagebuilder-source
              mountPath: /workspace
        - name: drycc-imagebuilder-registry
          command: ["init-stack"]
          args: ["/bin/sh", "-c", "exec /imagebuilder/prebuild /imagebuilder/registry"]
          restartPolicy: Always
          env:
            - name: GATEWAY_HOST
              value: 127.0.0.1:5555
            - name: DRYCC_REGISTRY_HOST
              valueFrom:
                secretKeyRef:
                  name: builder-secret
                  key: registry-host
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
          startupProbe:
            exec:
              command:
                - /bin/sh
                - -c
                - 'curl -s -o /dev/null -u "${GATEWAY_USER}:${GATEWAY_PASS}" "http://${GATEWAY_HOST}/v2/"'
          readinessProbe:
            exec:
              command:
                - /bin/sh
                - -c
                - 'curl -s -o /dev/null -u "${GATEWAY_USER}:${GATEWAY_PASS}" "http://${GATEWAY_HOST}/v2/"'
          volumeMounts:
            - name: drycc-registry-tls
              mountPath: /etc/imagebuilder/tls
              readOnly: true
      containers:
        - name: drycc-imagebuilder
          command: ["init-stack"]
          args: ["/bin/sh", "-c", "exec /imagebuilder/prebuild /imagebuilder/build"]
          imagePullPolicy: IfNotPresent
          securityContext:
            privileged: true
          resources:
            limits:
              memory: 1Gi
          env:
            - name: GATEWAY_HOST
              value: 127.0.0.1:5555
            - name: STATIC_KEY
              value: static-value
          volumeMounts:
            - name: imagebuilder-config
              mountPath: /etc/imagebuilder
              readOnly: true
            - name: imagebuilder-source
              mountPath: /workspace
      volumes:
        - name: imagebuilder-config
          configMap:
            name: imagebuilder-config
            items:
              - key: buildpacks
                path: buildpacks
              - key: lifecycle
                path: lifecycle
              - key: registries.conf
                path: registries.conf
        - name: imagebuilder-source
          emptyDir: {}
        - name: drycc-registry-tls
          secret:
            secretName: drycc-registry-tls
            items:
              - key: ca.crt
                path: ca.crt
`

func writeJobTemplate(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "job.yaml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

func templateForConstruction(t *testing.T) *batchv1.Job {
	t.Helper()
	job, err := loadImagebuilderJobTemplate(writeJobTemplate(t, validJobTemplate))
	require.NoError(t, err)
	return job
}

func constructionInput() imagebuilderJobInput {
	return imagebuilderJobInput{
		Name:         "imagebuild-test",
		Namespace:    "test-namespace",
		Image:        "registry.example.com/drycc/imagebuilder:test",
		TarKey:       "home/test/tar",
		GitShortHash: "deadbeef",
		OutputImage:  "127.0.0.1:5555/test/test-web:git-deadbeef",
		BuilderEnv: map[string]string{
			"DRYCC_STACK":                 "buildpack",
			"DRYCC_STORAGE_BUCKET":        "long-lived-bucket",
			"DRYCC_STORAGE_ENDPOINT":      "https://long-lived-storage.example.com",
			"DRYCC_STORAGE_ACCESSKEY":     "long-lived-storage-access",
			"DRYCC_STORAGE_SECRETKEY":     "long-lived-storage-secret",
			"DRYCC_STORAGE_PATH_STYLE":    "false",
			"DRYCC_REGISTRY_LOCATION":     "on-cluster",
			"DRYCC_REGISTRY_HOST":         "drycc-registry:5000",
			"DRYCC_REGISTRY_PROXY_HOST":   "127.0.0.1:5555",
			"DRYCC_REGISTRY_ORGANIZATION": "test",
			"DRYCC_REGISTRY_USERNAME":     "long-lived-registry-user",
			"DRYCC_REGISTRY_PASSWORD":     "long-lived-registry-password",
		},
		AppValues: []api.ConfigValue{
			{Group: "global", ConfigVar: api.ConfigVar{Name: "GLOBAL_KEY", Value: "global-value"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "TAR_PATH", Value: "application-tar"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "DRYCC_STACK", Value: "global-stack"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "DRYCC_STORAGE_SECRETKEY", Value: "application-storage-secret"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "DRYCC_REGISTRY_PASSWORD", Value: "application-registry-secret"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "GATEWAY_PASS", Value: "application-gateway-secret"}},
			{Group: "web", ConfigVar: api.ConfigVar{Name: "WEB_ONLY", Value: "not-included"}},
		},
		Debug: true,
	}
}

func jobRoles(t *testing.T, job *batchv1.Job) (*corev1.Container, *corev1.Container, *corev1.Container) {
	t.Helper()
	require.Len(t, job.Spec.Template.Spec.InitContainers, 2)
	require.Len(t, job.Spec.Template.Spec.Containers, 1)
	return &job.Spec.Template.Spec.InitContainers[0],
		&job.Spec.Template.Spec.InitContainers[1],
		&job.Spec.Template.Spec.Containers[0]
}

func requireEnv(t *testing.T, container *corev1.Container, name string) corev1.EnvVar {
	t.Helper()
	for _, env := range container.Env {
		if env.Name == name {
			return env
		}
	}
	t.Fatalf("%s has no environment variable %s", container.Name, name)
	return corev1.EnvVar{}
}

func assertEnvValue(t *testing.T, container *corev1.Container, name, expected string) {
	t.Helper()
	env := requireEnv(t, container, name)
	assert.Equal(t, expected, env.Value, "%s/%s", container.Name, name)
	assert.Nil(t, env.ValueFrom, "%s/%s must be literal", container.Name, name)
}

func assertEnvAbsent(t *testing.T, container *corev1.Container, name string) {
	t.Helper()
	for _, env := range container.Env {
		assert.NotEqual(t, name, env.Name, "%s must not receive %s", container.Name, name)
	}
}

func assertSecretRef(t *testing.T, container *corev1.Container, name, secretName, key string) {
	t.Helper()
	env := requireEnv(t, container, name)
	assert.Empty(t, env.Value, "%s/%s must not copy a Secret value", container.Name, name)
	require.NotNil(t, env.ValueFrom, "%s/%s", container.Name, name)
	require.NotNil(t, env.ValueFrom.SecretKeyRef, "%s/%s", container.Name, name)
	assert.Equal(t, secretName, env.ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, key, env.ValueFrom.SecretKeyRef.Key)
}

func TestLoadImagebuilderJobTemplate(t *testing.T) {
	job, err := loadImagebuilderJobTemplate(writeJobTemplate(t, validJobTemplate))
	require.NoError(t, err)
	assert.Equal(t, "Job", job.Kind)
	assert.Equal(t, int64(42), *job.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, int32(100), *job.Spec.TTLSecondsAfterFinished)
	source, gateway, build := jobRoles(t, job)
	assert.Equal(t, "drycc-imagebuilder-source", source.Name)
	assert.Equal(t, "drycc-imagebuilder-registry", gateway.Name)
	assert.Equal(t, "drycc-imagebuilder", build.Name)
	assert.Equal(t, resource.MustParse("1Gi"), build.Resources.Limits[corev1.ResourceMemory])
	assert.Len(t, job.Spec.Template.Spec.Volumes, 3)

	_, err = loadImagebuilderJobTemplate(writeJobTemplate(t,
		strings.Replace(validJobTemplate, "restartPolicy: Never", "restartPolicy: OnFailure", 1)))
	assert.NoError(t, err, "OnFailure is valid for a Job")
}

func TestLoadImagebuilderJobTemplateRejectsInvalidYAML(t *testing.T) {
	for name, contents := range map[string]string{
		"invalid yaml":     "spec:\n  containers: [",
		"wrong kind":       "apiVersion: batch/v1\nkind: CronJob\nspec: {}\n",
		"missing deadline": "apiVersion: batch/v1\nkind: Job\nspec:\n  template:\n    spec:\n      containers: []\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadImagebuilderJobTemplate(writeJobTemplate(t, contents))
			assert.Error(t, err)
		})
	}
}

func TestValidateImagebuilderJobTemplateRequiresNamedRolesAndIsolation(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	cases := map[string]struct {
		mutate        func(*batchv1.Job)
		errorContains string
	}{
		"legacy single container": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers = nil },
			errorContains: "legacy single-container",
		},
		"wrong source name": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[0].Name = "source" },
			errorContains: "drycc-imagebuilder-source",
		},
		"wrong gateway name": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[1].Name = "gateway" },
			errorContains: "drycc-imagebuilder-registry",
		},
		"wrong main name": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.Containers[0].Name = "builder" },
			errorContains: "drycc-imagebuilder",
		},
		"extra main container": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.Containers = append(job.Spec.Template.Spec.Containers, corev1.Container{Name: "extra"})
			},
			errorContains: "exactly one main container",
		},
		"source is a sidecar": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[0].RestartPolicy = &always },
			errorContains: "regular init",
		},
		"gateway is a regular init": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[1].RestartPolicy = nil },
			errorContains: "native sidecar",
		},
		"missing startup probe": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[1].StartupProbe = nil },
			errorContains: "startupProbe",
		},
		"missing readiness probe": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[1].ReadinessProbe = nil },
			errorContains: "readinessProbe",
		},
		"shared process namespace": {
			mutate: func(job *batchv1.Job) {
				shared := true
				job.Spec.Template.Spec.ShareProcessNamespace = &shared
			},
			errorContains: "shareProcessNamespace",
		},
		"template image": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.InitContainers[1].Image = "should-not-be-set" },
			errorContains: "must not set images",
		},
		"wrong role command": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.InitContainers[0].Args[2] = "exec /imagebuilder/prebuild /imagebuilder/build"
			},
			errorContains: "fetch-source",
		},
		"missing public config items": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.Volumes[0].ConfigMap.Items = nil },
			errorContains: "public imagebuilder config",
		},
		"real registry auth config": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.Volumes[0].ConfigMap.Items = append(job.Spec.Template.Spec.Volumes[0].ConfigMap.Items,
					corev1.KeyToPath{Key: "auths.json", Path: "auths.json"})
			},
			errorContains: "public imagebuilder config",
		},
		"gateway has workspace": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.InitContainers[1].VolumeMounts = append(job.Spec.Template.Spec.InitContainers[1].VolumeMounts,
					corev1.VolumeMount{Name: "imagebuilder-source", MountPath: "/workspace"})
			},
			errorContains: "workspace",
		},
		"shared tmp mount": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.InitContainers[1].VolumeMounts = append(job.Spec.Template.Spec.InitContainers[1].VolumeMounts,
					corev1.VolumeMount{Name: "imagebuilder-source", MountPath: "/tmp"})
			},
			errorContains: "gateway mounts",
		},
		"build receives storage secret": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.Containers[0].Env = append(job.Spec.Template.Spec.Containers[0].Env,
					corev1.EnvVar{Name: "DRYCC_STORAGE_SECRETKEY", Value: "secret"})
			},
			errorContains: "build container",
		},
		"build receives registry secret by reference": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.Containers[0].Env = append(job.Spec.Template.Spec.Containers[0].Env,
					corev1.EnvVar{Name: "DRYCC_REGISTRY_PASSWORD", ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "registry-secret"}, Key: "password"},
					}})
			},
			errorContains: "build container",
		},
		"build receives envFrom": {
			mutate: func(job *batchv1.Job) {
				job.Spec.Template.Spec.Containers[0].EnvFrom = []corev1.EnvFromSource{{}}
			},
			errorContains: "envFrom",
		},
		"zero deadline": {
			mutate:        func(job *batchv1.Job) { *job.Spec.ActiveDeadlineSeconds = 0 },
			errorContains: "activeDeadlineSeconds",
		},
		"invalid restart policy": {
			mutate:        func(job *batchv1.Job) { job.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways },
			errorContains: "restartPolicy",
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			job := templateForConstruction(t)
			test.mutate(job)
			err := validateImagebuilderJobTemplate(job)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.errorContains)
		})
	}
}

func setTemplateSecretRef(t *testing.T, container *corev1.Container, name, secretName, key string) {
	t.Helper()
	for index := range container.Env {
		if container.Env[index].Name == name {
			container.Env[index].Value = ""
			container.Env[index].ValueFrom = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key,
			}}
			return
		}
	}
	t.Fatalf("%s has no environment variable %s", container.Name, name)
}

func TestValidateImagebuilderJobTemplateRejectsBuildValueFrom(t *testing.T) {
	valueSources := map[string]*corev1.EnvVarSource{
		"secret": {SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "registry-secret"}, Key: "password",
		}},
		"configMap": {ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "imagebuilder-config"}, Key: "lifecycle",
		}},
		"field":         {FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}},
		"resourceField": {ResourceFieldRef: &corev1.ResourceFieldSelector{ContainerName: buildContainerName, Resource: "limits.memory"}},
	}
	for name, valueSource := range valueSources {
		t.Run(name, func(t *testing.T) {
			job := templateForConstruction(t)
			_, _, build := jobRoles(t, job)
			build.Env = append(build.Env, corev1.EnvVar{Name: "STATIC_KEY", ValueFrom: valueSource})
			err := validateImagebuilderJobTemplate(job)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "STATIC_KEY")
			assert.Contains(t, err.Error(), "valueFrom")
		})
	}
}

func TestValidateImagebuilderJobTemplateRequiresCanonicalGatewayProbes(t *testing.T) {
	for _, probeName := range []string{"startupProbe", "readinessProbe"} {
		for _, mutation := range []struct {
			name    string
			command []string
		}{
			{name: "true exec", command: []string{"/bin/true"}},
			{name: "unauthenticated loopback v2", command: []string{"/bin/sh", "-c", `curl -s -o /dev/null "http://${GATEWAY_HOST}/v2/"`}},
			{name: "authenticated wrong path", command: []string{"/bin/sh", "-c", `curl -s -o /dev/null -u "${GATEWAY_USER}:${GATEWAY_PASS}" "http://${GATEWAY_HOST}/healthz"`}},
			{name: "authenticated remote registry", command: []string{"/bin/sh", "-c", `curl -s -o /dev/null -u "${GATEWAY_USER}:${GATEWAY_PASS}" "https://drycc-registry:5000/v2/"`}},
		} {
			t.Run(probeName+" "+mutation.name, func(t *testing.T) {
				job := templateForConstruction(t)
				_, gateway, _ := jobRoles(t, job)
				probe := gateway.StartupProbe
				if probeName == "readinessProbe" {
					probe = gateway.ReadinessProbe
				}
				probe.Exec = &corev1.ExecAction{Command: mutation.command}
				err := validateImagebuilderJobTemplate(job)
				require.Error(t, err)
				assert.Contains(t, err.Error(), probeName)
				assert.Contains(t, err.Error(), "authenticated loopback /v2/ exec")
			})
		}
	}
}

func TestValidateImagebuilderJobTemplateSecretRefContract(t *testing.T) {
	t.Run("supported internal and external refs are accepted", func(t *testing.T) {
		job := templateForConstruction(t)
		source, gateway, _ := jobRoles(t, job)
		for _, ref := range []struct {
			container *corev1.Container
			name      string
			key       string
		}{
			{source, "DRYCC_STORAGE_BUCKET", "storage-bucket"},
			{source, "DRYCC_STORAGE_ENDPOINT", "storage-endpoint"},
			{source, "DRYCC_STORAGE_ACCESSKEY", "storage-accesskey"},
			{source, "DRYCC_STORAGE_SECRETKEY", "storage-secretkey"},
			{source, "DRYCC_STORAGE_PATH_STYLE", "storage-path-style"},
			{gateway, "DRYCC_REGISTRY_HOST", "registry-host"},
			{gateway, "DRYCC_REGISTRY_USERNAME", "registry-username"},
			{gateway, "DRYCC_REGISTRY_PASSWORD", "registry-password"},
		} {
			setTemplateSecretRef(t, ref.container, ref.name, "builder-secret", ref.key)
		}
		require.NoError(t, validateImagebuilderJobTemplate(job))
	})

	for _, mutation := range []struct {
		name       string
		gateway    bool
		envName    string
		secretName string
		key        string
	}{
		{name: "source wrong-role registry Secret", envName: "DRYCC_STORAGE_ACCESSKEY", secretName: "registry-secret", key: "password"},
		{name: "source aliased storage Secret", envName: "DRYCC_STORAGE_SECRETKEY", secretName: "storage-creds-alias", key: "secretkey"},
		{name: "source bucket wrong key", envName: "DRYCC_STORAGE_BUCKET", secretName: "builder-secret", key: "storage-endpoint"},
		{name: "source endpoint wrong-role key", envName: "DRYCC_STORAGE_ENDPOINT", secretName: "builder-secret", key: "registry-host"},
		{name: "source path style wrong key", envName: "DRYCC_STORAGE_PATH_STYLE", secretName: "builder-secret", key: "storage-bucket"},
		{name: "gateway wrong-role storage Secret", gateway: true, envName: "DRYCC_REGISTRY_USERNAME", secretName: "storage-creds", key: "accesskey"},
		{name: "gateway aliased registry Secret", gateway: true, envName: "DRYCC_REGISTRY_PASSWORD", secretName: "registry-secret-alias", key: "password"},
		{name: "gateway host wrong-role key", gateway: true, envName: "DRYCC_REGISTRY_HOST", secretName: "builder-secret", key: "storage-endpoint"},
		{name: "gateway internal username password swap", gateway: true, envName: "DRYCC_REGISTRY_USERNAME", secretName: "registry-secret", key: "password"},
		{name: "gateway external password username swap", gateway: true, envName: "DRYCC_REGISTRY_PASSWORD", secretName: "builder-secret", key: "registry-username"},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			job := templateForConstruction(t)
			source, gateway, _ := jobRoles(t, job)
			container := source
			if mutation.gateway {
				container = gateway
			}
			setTemplateSecretRef(t, container, mutation.envName, mutation.secretName, mutation.key)
			err := validateImagebuilderJobTemplate(job)
			require.Error(t, err)
			assert.Contains(t, err.Error(), mutation.envName)
			assert.Contains(t, err.Error(), "secretKeyRef")
		})
	}

	for _, mutation := range []struct {
		name    string
		gateway bool
		envName string
	}{
		{name: "source non-secret fieldRef", envName: "DRYCC_STORAGE_BUCKET"},
		{name: "gateway non-secret fieldRef", gateway: true, envName: "DRYCC_REGISTRY_HOST"},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			job := templateForConstruction(t)
			source, gateway, _ := jobRoles(t, job)
			container := source
			if mutation.gateway {
				container = gateway
			}
			for index := range container.Env {
				if container.Env[index].Name == mutation.envName {
					container.Env[index].ValueFrom = &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}
				}
			}
			err := validateImagebuilderJobTemplate(job)
			require.Error(t, err)
			assert.Contains(t, err.Error(), mutation.envName)
			assert.Contains(t, err.Error(), "secretKeyRef")
		})
	}
}

func TestNewImagebuilderJobRoutesDynamicInputByRole(t *testing.T) {
	template := templateForConstruction(t)
	job, err := newImagebuilderJob(template, constructionInput())
	require.NoError(t, err)

	assert.Equal(t, "imagebuild-test", job.Name)
	assert.Equal(t, "test-namespace", job.Namespace)
	assert.Equal(t, "imagebuild-test", job.Labels["job-name"])
	assert.Equal(t, "imagebuild-test", job.Spec.Template.Labels["job-name"])
	assert.Equal(t, "worker", job.Spec.Template.Spec.NodeSelector["pool"])
	source, gateway, build := jobRoles(t, job)
	for _, container := range []*corev1.Container{source, gateway, build} {
		assert.Equal(t, "registry.example.com/drycc/imagebuilder:test", container.Image)
	}
	assert.Equal(t, corev1.PullIfNotPresent, build.ImagePullPolicy)
	assert.True(t, *build.SecurityContext.Privileged)

	assertEnvValue(t, source, "TAR_PATH", "home/test/tar")
	assertSecretRef(t, source, "DRYCC_STORAGE_BUCKET", "builder-secret", "storage-bucket")
	assertSecretRef(t, source, "DRYCC_STORAGE_ENDPOINT", "builder-secret", "storage-endpoint")
	assertSecretRef(t, source, "DRYCC_STORAGE_ACCESSKEY", "storage-creds", "accesskey")
	assertSecretRef(t, source, "DRYCC_STORAGE_SECRETKEY", "storage-creds", "secretkey")
	assertEnvValue(t, source, "DRYCC_STORAGE_PATH_STYLE", "false")
	for _, name := range []string{"IMAGE_NAME", "SOURCE_VERSION", "GLOBAL_KEY", "GATEWAY_HOST", "GATEWAY_USER", "GATEWAY_PASS", "DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD"} {
		assertEnvAbsent(t, source, name)
	}

	assertEnvValue(t, gateway, "IMAGE_NAME", constructionInput().OutputImage)
	assertEnvValue(t, gateway, "DRYCC_REGISTRY_LOCATION", "on-cluster")
	assertSecretRef(t, gateway, "DRYCC_REGISTRY_HOST", "builder-secret", "registry-host")
	assertSecretRef(t, gateway, "DRYCC_REGISTRY_USERNAME", "registry-secret", "username")
	assertSecretRef(t, gateway, "DRYCC_REGISTRY_PASSWORD", "registry-secret", "password")
	for _, name := range []string{"TAR_PATH", "DRYCC_STORAGE_ACCESSKEY", "DRYCC_STORAGE_SECRETKEY", "DRYCC_REGISTRY_PROXY_HOST", "DRYCC_REGISTRY_ORGANIZATION", "GLOBAL_KEY", "DRYCC_DEBUG"} {
		assertEnvAbsent(t, gateway, name)
	}

	assertEnvValue(t, build, "IMAGE_NAME", constructionInput().OutputImage)
	assertEnvValue(t, build, "DRYCC_STACK", "buildpack")
	assertEnvValue(t, build, "DRYCC_REGISTRY_LOCATION", "on-cluster")
	assertEnvValue(t, build, "GLOBAL_KEY", "global-value")
	assertEnvValue(t, build, "STATIC_KEY", "static-value")
	assertEnvValue(t, build, "DRYCC_DEBUG", "1")
	for _, name := range []string{
		"TAR_PATH", "SOURCE_VERSION", "WEB_ONLY", "DRYCC_STORAGE_BUCKET", "DRYCC_STORAGE_ENDPOINT",
		"DRYCC_STORAGE_ACCESSKEY", "DRYCC_STORAGE_SECRETKEY", "DRYCC_REGISTRY_HOST", "DRYCC_REGISTRY_PROXY_HOST",
		"DRYCC_REGISTRY_ORGANIZATION", "DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD",
	} {
		assertEnvAbsent(t, build, name)
	}

	gatewayUser := requireEnv(t, gateway, "GATEWAY_USER")
	gatewayPass := requireEnv(t, gateway, "GATEWAY_PASS")
	assertEnvValue(t, build, "GATEWAY_USER", gatewayUser.Value)
	assertEnvValue(t, build, "GATEWAY_PASS", gatewayPass.Value)
	assertEnvValue(t, gateway, "GATEWAY_HOST", "127.0.0.1:5555")
	assertEnvValue(t, build, "GATEWAY_HOST", "127.0.0.1:5555")

	for _, container := range []*corev1.Container{source, gateway, build} {
		seen := map[string]bool{}
		for _, env := range container.Env {
			assert.False(t, seen[env.Name], "%s appears more than once in %s", env.Name, container.Name)
			seen[env.Name] = true
		}
	}

	build.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("2Gi")
	build.Env[0].Value = "changed"
	source.Image = "changed"
	job.Labels["app"] = "changed"
	job.Spec.Template.Labels["app"] = "changed"
	job.Spec.Template.Spec.Volumes[0].Name = "changed"
	assert.Equal(t, resource.MustParse("1Gi"), template.Spec.Template.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])
	assert.Empty(t, template.Spec.Template.Spec.Containers[0].Image)
	assert.Empty(t, template.Spec.Template.Spec.InitContainers[0].Image)
	assert.Nil(t, template.Labels)
	assert.Nil(t, template.Spec.Template.Labels)
	assert.Equal(t, "127.0.0.1:5555", template.Spec.Template.Spec.Containers[0].Env[0].Value)
	assert.Equal(t, "static-value", requireEnv(t, &template.Spec.Template.Spec.Containers[0], "STATIC_KEY").Value)
	assert.Equal(t, "imagebuilder-config", template.Spec.Template.Spec.Volumes[0].Name)
}

func TestNewImagebuilderJobIsolatesWorkspaceAndPublicConfig(t *testing.T) {
	job, err := newImagebuilderJob(templateForConstruction(t), constructionInput())
	require.NoError(t, err)
	source, gateway, build := jobRoles(t, job)

	require.Len(t, source.VolumeMounts, 1)
	assert.Equal(t, "imagebuilder-source", source.VolumeMounts[0].Name)
	assert.Equal(t, "/workspace", source.VolumeMounts[0].MountPath)
	assert.False(t, source.VolumeMounts[0].ReadOnly)
	require.Len(t, gateway.VolumeMounts, 1)
	assert.Equal(t, "drycc-registry-tls", gateway.VolumeMounts[0].Name)
	assert.Equal(t, "/etc/imagebuilder/tls", gateway.VolumeMounts[0].MountPath)
	assert.True(t, gateway.VolumeMounts[0].ReadOnly)
	require.Len(t, build.VolumeMounts, 2)
	assert.Equal(t, "imagebuilder-config", build.VolumeMounts[0].Name)
	assert.Equal(t, "imagebuilder-source", build.VolumeMounts[1].Name)

	for _, volume := range job.Spec.Template.Spec.Volumes {
		switch volume.Name {
		case "imagebuilder-source":
			assert.NotNil(t, volume.EmptyDir)
		case "imagebuilder-config":
			require.NotNil(t, volume.ConfigMap)
			assert.ElementsMatch(t, []string{"buildpacks", "lifecycle", "registries.conf"}, []string{
				volume.ConfigMap.Items[0].Key, volume.ConfigMap.Items[1].Key, volume.ConfigMap.Items[2].Key,
			})
		case "drycc-registry-tls":
			require.NotNil(t, volume.Secret)
			assert.Equal(t, "drycc-registry-tls", volume.Secret.SecretName)
			require.Len(t, volume.Secret.Items, 1)
			assert.Equal(t, "ca.crt", volume.Secret.Items[0].Key)
		default:
			t.Fatalf("unexpected shared volume %s", volume.Name)
		}
	}
}

func TestNewImagebuilderJobGeneratesRandomGatewayCredentials(t *testing.T) {
	template := templateForConstruction(t)
	first, err := newImagebuilderJob(template, constructionInput())
	require.NoError(t, err)
	second, err := newImagebuilderJob(template, constructionInput())
	require.NoError(t, err)

	_, firstGateway, firstBuild := jobRoles(t, first)
	_, secondGateway, _ := jobRoles(t, second)
	for _, name := range []string{"GATEWAY_USER", "GATEWAY_PASS"} {
		firstValue := requireEnv(t, firstGateway, name).Value
		assert.Equal(t, firstValue, requireEnv(t, firstBuild, name).Value)
		assert.NotEqual(t, firstValue, requireEnv(t, secondGateway, name).Value, "%s must be random per Job", name)
		decoded, err := base64.RawURLEncoding.DecodeString(firstValue)
		require.NoError(t, err, "%s must use a log-safe encoding", name)
		assert.Len(t, decoded, 32, "%s must carry 256 bits of randomness", name)
	}
}

func TestNewImagebuilderJobValidatesGatewayHostAndSecretRefs(t *testing.T) {
	t.Run("host must match the on-cluster image proxy", func(t *testing.T) {
		input := constructionInput()
		input.BuilderEnv["DRYCC_REGISTRY_PROXY_HOST"] = "127.0.0.1:6666"
		_, err := newImagebuilderJob(templateForConstruction(t), input)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "IMAGE_NAME")
	})

	t.Run("host must be loopback", func(t *testing.T) {
		input := constructionInput()
		input.BuilderEnv["DRYCC_REGISTRY_PROXY_HOST"] = "0.0.0.0:5555"
		input.OutputImage = "0.0.0.0:5555/test/test-web:git-deadbeef"
		_, err := newImagebuilderJob(templateForConstruction(t), input)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "127.0.0.1")
	})

	t.Run("long-lived credentials require secret refs", func(t *testing.T) {
		template := templateForConstruction(t)
		source, _, _ := jobRoles(t, template)
		for index, env := range source.Env {
			if env.Name == "DRYCC_STORAGE_SECRETKEY" {
				source.Env[index].Value = "template-secret"
				source.Env[index].ValueFrom = nil
			}
		}
		_, err := newImagebuilderJob(template, constructionInput())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "DRYCC_STORAGE_SECRETKEY")
		assert.Contains(t, err.Error(), "secretKeyRef")
	})

	credentials := []struct {
		name    string
		gateway bool
	}{
		{name: "DRYCC_STORAGE_ACCESSKEY"},
		{name: "DRYCC_STORAGE_SECRETKEY"},
		{name: "DRYCC_REGISTRY_USERNAME", gateway: true},
		{name: "DRYCC_REGISTRY_PASSWORD", gateway: true},
	}
	valueSources := []struct {
		name      string
		value     string
		valueFrom *corev1.EnvVarSource
	}{
		{name: "literal", value: "template-secret"},
		{name: "configMapKeyRef", valueFrom: &corev1.EnvVarSource{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "builder-config"},
				Key:                  "credential",
			},
		}},
	}
	for _, credential := range credentials {
		for _, valueSource := range valueSources {
			t.Run(credential.name+" "+valueSource.name+" without builder input", func(t *testing.T) {
				template := templateForConstruction(t)
				source, gateway, _ := jobRoles(t, template)
				container := source
				if credential.gateway {
					container = gateway
				}
				for index, env := range container.Env {
					if env.Name == credential.name {
						container.Env[index].Value = valueSource.value
						container.Env[index].ValueFrom = valueSource.valueFrom
					}
				}
				input := constructionInput()
				delete(input.BuilderEnv, credential.name)

				_, err := newImagebuilderJob(template, input)
				require.Error(t, err)
				assert.Contains(t, err.Error(), credential.name)
				assert.Contains(t, err.Error(), "secretKeyRef")
			})
		}
	}

	t.Run("valid secret refs do not require builder input", func(t *testing.T) {
		input := constructionInput()
		for _, name := range []string{
			"DRYCC_STORAGE_ACCESSKEY", "DRYCC_STORAGE_SECRETKEY",
			"DRYCC_REGISTRY_USERNAME", "DRYCC_REGISTRY_PASSWORD",
		} {
			delete(input.BuilderEnv, name)
		}
		job, err := newImagebuilderJob(templateForConstruction(t), input)
		require.NoError(t, err)
		source, gateway, _ := jobRoles(t, job)
		assertSecretRef(t, source, "DRYCC_STORAGE_ACCESSKEY", "storage-creds", "accesskey")
		assertSecretRef(t, source, "DRYCC_STORAGE_SECRETKEY", "storage-creds", "secretkey")
		assertSecretRef(t, gateway, "DRYCC_REGISTRY_USERNAME", "registry-secret", "username")
		assertSecretRef(t, gateway, "DRYCC_REGISTRY_PASSWORD", "registry-secret", "password")
	})
}

func TestImagebuilderJobWaitDuration(t *testing.T) {
	assert.Equal(t, 42*time.Second, imagebuilderJobWaitDuration(&Config{BuilderPodWaitDurationMSec: 1000}, 42))
	assert.Equal(t, 90*time.Second, imagebuilderJobWaitDuration(&Config{BuilderPodWaitDurationMSec: 90000}, 42))
}
