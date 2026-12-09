package gitreceive

import (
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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const validJobTemplate = `apiVersion: batch/v1
kind: Job
spec:
  activeDeadlineSeconds: 42
  ttlSecondsAfterFinished: 100
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: drycc-imagebuilder
          resources:
            limits:
              memory: 1Gi
          securityContext:
            privileged: true
          volumeMounts:
            - name: imagebuilder-config
              mountPath: /etc/imagebuilder
              readOnly: true
      volumes:
        - name: imagebuilder-config
          configMap:
            name: imagebuilder-config
`

func writeJobTemplate(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "job.yaml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	return path
}

func TestLoadImagebuilderJobTemplate(t *testing.T) {
	job, err := loadImagebuilderJobTemplate(writeJobTemplate(t, validJobTemplate))
	require.NoError(t, err)
	assert.Equal(t, "Job", job.Kind)
	assert.Equal(t, int64(42), *job.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, int32(100), *job.Spec.TTLSecondsAfterFinished)
	assert.Equal(t, resource.MustParse("1Gi"), job.Spec.Template.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])
	assert.Len(t, job.Spec.Template.Spec.Volumes, 1)

	_, err = loadImagebuilderJobTemplate(writeJobTemplate(t,
		strings.Replace(validJobTemplate, "restartPolicy: Never", "restartPolicy: OnFailure", 1)))
	assert.NoError(t, err, "OnFailure is valid for a Job")
}

func TestLoadImagebuilderJobTemplateRejectsInvalidInput(t *testing.T) {
	cases := map[string]string{
		"invalid yaml":           "spec:\n  containers: [",
		"wrong kind":             "apiVersion: batch/v1\nkind: CronJob\nspec: {}\n",
		"zero containers":        "apiVersion: batch/v1\nkind: Job\nspec:\n  activeDeadlineSeconds: 42\n  template:\n    spec:\n      containers: []\n",
		"multiple containers":    "apiVersion: batch/v1\nkind: Job\nspec:\n  activeDeadlineSeconds: 42\n  template:\n    spec:\n      containers:\n        - name: one\n        - name: two\n",
		"missing deadline":       "apiVersion: batch/v1\nkind: Job\nspec:\n  template:\n    spec:\n      containers:\n        - name: one\n",
		"zero deadline":          "apiVersion: batch/v1\nkind: Job\nspec:\n  activeDeadlineSeconds: 0\n  template:\n    spec:\n      containers:\n        - name: one\n",
		"negative deadline":      "apiVersion: batch/v1\nkind: Job\nspec:\n  activeDeadlineSeconds: -1\n  template:\n    spec:\n      containers:\n        - name: one\n",
		"template image":         "apiVersion: batch/v1\nkind: Job\nspec:\n  activeDeadlineSeconds: 42\n  template:\n    spec:\n      containers:\n        - name: one\n          image: should-not-be-set\n",
		"missing restart policy": strings.Replace(validJobTemplate, "      restartPolicy: Never\n", "", 1),
		"invalid restart policy": strings.Replace(validJobTemplate, "restartPolicy: Never", "restartPolicy: Always", 1),
		"missing runtime volume": strings.Replace(validJobTemplate, "      volumes:\n        - name: imagebuilder-config\n          configMap:\n            name: imagebuilder-config\n", "", 1),
		"missing runtime mount":  strings.Replace(validJobTemplate, "          volumeMounts:\n            - name: imagebuilder-config\n              mountPath: /etc/imagebuilder\n              readOnly: true\n", "", 1),
	}
	for name, contents := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := loadImagebuilderJobTemplate(writeJobTemplate(t, contents))
			assert.Error(t, err)
		})
	}
}

func templateForConstruction() *batchv1.Job {
	deadline := int64(42)
	privileged := true
	return &batchv1.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		Spec: batchv1.JobSpec{
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					NodeSelector:  map[string]string{"pool": "worker"},
					Containers: []corev1.Container{{
						Name:            "drycc-imagebuilder",
						ImagePullPolicy: corev1.PullIfNotPresent,
						SecurityContext: &corev1.SecurityContext{Privileged: &privileged},
						Resources: corev1.ResourceRequirements{
							Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")},
						},
						Env: []corev1.EnvVar{
							{Name: "TAR_PATH", Value: "template-value"},
							{Name: "STATIC_KEY", Value: "static-value"},
						},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "imagebuilder-config",
							MountPath: "/etc/imagebuilder",
							ReadOnly:  true,
						}},
					}},
					Volumes: []corev1.Volume{{
						Name: "imagebuilder-config",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: "imagebuilder-config"},
							},
						},
					}},
				},
			},
		},
	}
}

func TestNewImagebuilderJobUsesTemplateAndDynamicInput(t *testing.T) {
	template := templateForConstruction()
	job, err := newImagebuilderJob(template, imagebuilderJobInput{
		Name:         "imagebuild-test",
		Namespace:    "test-namespace",
		Image:        "registry.example.com/drycc/imagebuilder:test",
		TarKey:       "home/test/tar",
		GitShortHash: "deadbeef",
		OutputImage:  "registry.example.com/apps/test:git-deadbeef",
		BuilderEnv: map[string]string{
			"DRYCC_STACK":             "buildpack",
			"DRYCC_REGISTRY_LOCATION": "on-cluster",
		},
		AppValues: []api.ConfigValue{
			{Group: "global", ConfigVar: api.ConfigVar{Name: "GLOBAL_KEY", Value: "global-value"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "TAR_PATH", Value: "global-tar"}},
			{Group: "global", ConfigVar: api.ConfigVar{Name: "DRYCC_STACK", Value: "global-stack"}},
			{Group: "web", ConfigVar: api.ConfigVar{Name: "WEB_ONLY", Value: "not-included"}},
		},
		Debug: true,
	})
	require.NoError(t, err)

	assert.Equal(t, "imagebuild-test", job.Name)
	assert.Equal(t, "test-namespace", job.Namespace)
	assert.Equal(t, "drycc-imagebuilder", job.Labels["app"])
	assert.Equal(t, "imagebuild-test", job.Labels["job-name"])
	assert.Equal(t, "imagebuild-test", job.Spec.Template.Labels["job-name"])
	container := job.Spec.Template.Spec.Containers[0]
	assert.Equal(t, "registry.example.com/drycc/imagebuilder:test", container.Image)
	assert.Equal(t, corev1.PullIfNotPresent, container.ImagePullPolicy)
	assert.Equal(t, "worker", job.Spec.Template.Spec.NodeSelector["pool"])
	assert.Equal(t, resource.MustParse("1Gi"), container.Resources.Limits[corev1.ResourceMemory])
	assert.True(t, *container.SecurityContext.Privileged)

	for key, expected := range map[string]string{
		"TAR_PATH":                "home/test/tar",
		"SOURCE_VERSION":          "deadbeef",
		"IMAGE_NAME":              "registry.example.com/apps/test:git-deadbeef",
		"DRYCC_STACK":             "buildpack",
		"DRYCC_REGISTRY_LOCATION": "on-cluster",
		"GLOBAL_KEY":              "global-value",
		"STATIC_KEY":              "static-value",
		"DRYCC_DEBUG":             "1",
	} {
		value, err := envValueFromKey(job, key)
		require.NoError(t, err)
		assert.Equal(t, expected, value)
	}
	_, err = envValueFromKey(job, "WEB_ONLY")
	assert.Error(t, err)

	for _, name := range []string{"TAR_PATH", "SOURCE_VERSION", "IMAGE_NAME", "DRYCC_STACK", "DRYCC_DEBUG"} {
		count := 0
		for _, env := range job.Spec.Template.Spec.Containers[0].Env {
			if env.Name == name {
				count++
			}
		}
		assert.Equal(t, 1, count, "%s must appear exactly once", name)
	}

	container.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("2Gi")
	job.Labels["app"] = "changed"
	job.Spec.Template.Labels["app"] = "changed"
	job.Spec.Template.Spec.Containers[0].Env[0].Value = "changed"
	job.Spec.Template.Spec.Volumes[0].Name = "changed"
	assert.Equal(t, resource.MustParse("1Gi"), template.Spec.Template.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory])
	assert.Equal(t, corev1.PullIfNotPresent, template.Spec.Template.Spec.Containers[0].ImagePullPolicy)
	assert.Nil(t, template.Spec.Template.Labels)
	assert.Equal(t, "template-value", template.Spec.Template.Spec.Containers[0].Env[0].Value)
	assert.Equal(t, "imagebuilder-config", template.Spec.Template.Spec.Volumes[0].Name)
}

func TestNewImagebuilderJobRejectsInvalidTemplate(t *testing.T) {
	template := templateForConstruction()
	template.Spec.Template.Spec.Containers = nil
	_, err := newImagebuilderJob(template, imagebuilderJobInput{})
	assert.Error(t, err)
}

func TestImagebuilderJobWaitDuration(t *testing.T) {
	assert.Equal(t, 42*time.Second, imagebuilderJobWaitDuration(&Config{BuilderPodWaitDurationMSec: 1000}, 42))
	assert.Equal(t, 90*time.Second, imagebuilderJobWaitDuration(&Config{BuilderPodWaitDurationMSec: 90000}, 42))
}
