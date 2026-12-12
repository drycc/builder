package gitreceive

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/drycc/builder/pkg/k8s"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/cache"
)

func TestImagebuilderPodName(t *testing.T) {
	name := imagebuilderJobName("demo", "12345678")
	if !strings.HasPrefix(name, "imagebuild-demo-12345678-") {
		t.Errorf("expected pod name imagebuild-demo-12345678-*, got %s", name)
	}

	name = imagebuilderJobName("this-name-has-more-than-24-characters-in-length", "12345678")
	if !strings.HasPrefix(name, "imagebuild-this-name-has-more-than-24-charac-12345678-") {
		t.Errorf("expected pod name imagebuild-this-name-has-more-than-24-charac-12345678-*, got %s", name)
	}
	if len(name) > 63 {
		t.Errorf("expected imagebuilder pod name length to be <= 63 characters in length, got %d", len(name))
	}
}

func terminatedContainerStatus(name string, exitCode int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{
		Name: name,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: exitCode,
			Reason:   "Error",
		}},
	}
}

func TestCheckImagebuilderPodStatus(t *testing.T) {
	cases := map[string]struct {
		pod           *corev1.Pod
		errorContains string
	}{
		"main success and native sidecar teardown": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodSucceeded,
				InitContainerStatuses: []corev1.ContainerStatus{
					terminatedContainerStatus("drycc-imagebuilder-source", 0),
					terminatedContainerStatus("drycc-imagebuilder-registry", 137),
				},
				ContainerStatuses: []corev1.ContainerStatus{terminatedContainerStatus("drycc-imagebuilder", 0)},
			}},
		},
		"source init failure": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase:                 corev1.PodFailed,
				InitContainerStatuses: []corev1.ContainerStatus{terminatedContainerStatus("drycc-imagebuilder-source", 17)},
			}},
			errorContains: "drycc-imagebuilder-source exited with code 17",
		},
		"gateway startup failure": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				InitContainerStatuses: []corev1.ContainerStatus{
					terminatedContainerStatus("drycc-imagebuilder-source", 0),
					terminatedContainerStatus("drycc-imagebuilder-registry", 23),
				},
			}},
			errorContains: "drycc-imagebuilder-registry exited with code 23",
		},
		"build failure": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				InitContainerStatuses: []corev1.ContainerStatus{
					terminatedContainerStatus("drycc-imagebuilder-source", 0),
					terminatedContainerStatus("drycc-imagebuilder-registry", 137),
				},
				ContainerStatuses: []corev1.ContainerStatus{terminatedContainerStatus("drycc-imagebuilder", 42)},
			}},
			errorContains: "drycc-imagebuilder exited with code 42",
		},
		"build has no terminal state": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "drycc-imagebuilder",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			}},
			errorContains: "drycc-imagebuilder has no terminal status",
		},
		"missing main status cannot be accepted as success": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase: corev1.PodSucceeded,
				InitContainerStatuses: []corev1.ContainerStatus{
					terminatedContainerStatus("drycc-imagebuilder-source", 0),
					terminatedContainerStatus("drycc-imagebuilder-registry", 0),
				},
			}},
			errorContains: "drycc-imagebuilder has no terminal status",
		},
		"terminal pod reason remains diagnosable": {
			pod: &corev1.Pod{Status: corev1.PodStatus{
				Phase:   corev1.PodFailed,
				Reason:  "DeadlineExceeded",
				Message: "Job deadline elapsed",
			}},
			errorContains: "DeadlineExceeded: Job deadline elapsed",
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			err := checkImagebuilderPodStatus(test.pod)
			if test.errorContains == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.errorContains)
		})
	}
}

func TestWaitForPodReportsRoleStartupFailure(t *testing.T) {
	for _, role := range []string{"drycc-imagebuilder-source", "drycc-imagebuilder-registry"} {
		t.Run(role, func(t *testing.T) {
			statuses := []corev1.ContainerStatus{terminatedContainerStatus(role, 19)}
			if role == "drycc-imagebuilder-registry" {
				statuses = []corev1.ContainerStatus{
					terminatedContainerStatus("drycc-imagebuilder-source", 0),
					terminatedContainerStatus(role, 19),
				}
			}
			pod := &corev1.Pod{Status: corev1.PodStatus{
				Phase:                 corev1.PodFailed,
				InitContainerStatuses: statuses,
			}}
			pod.Labels = map[string]string{"job-name": "job", "heritage": "drycc"}
			store := cache.NewStore(cache.DeletionHandlingMetaNamespaceKeyFunc)
			require.NoError(t, store.Add(pod))
			watcher := &k8s.PodWatcher{Store: k8s.StoreToPodLister{Store: store}}

			err := waitForPod(watcher, "job", time.Hour, time.Millisecond, 50*time.Millisecond)
			require.Error(t, err)
			assert.Contains(t, err.Error(), role+" exited with code 19")
		})
	}
}

func TestCreateAppEnvConfigSecretErr(t *testing.T) {
	expectedErr := errors.New("get secret error")
	secretsClient := &k8s.FakeSecret{
		FnCreate: func(*corev1.Secret) (*corev1.Secret, error) {
			return &corev1.Secret{}, expectedErr
		},
	}
	err := createAppEnvConfigSecret(secretsClient, "test", nil)
	assert.Error(t, err, expectedErr)
}

func TestCreateAppEnvConfigSecretSuccess(t *testing.T) {
	secretsClient := &k8s.FakeSecret{
		FnCreate: func(*corev1.Secret) (*corev1.Secret, error) {
			return &corev1.Secret{}, nil
		},
	}
	err := createAppEnvConfigSecret(secretsClient, "test", nil)
	assert.Equal(t, err, nil)
}

func TestCreateAppEnvConfigSecretAlreadyExists(t *testing.T) {
	alreadyExistErr := apierrors.NewAlreadyExists(corev1.Resource("tests"), "1")
	secretsClient := &k8s.FakeSecret{
		FnCreate: func(*corev1.Secret) (*corev1.Secret, error) {
			return &corev1.Secret{}, alreadyExistErr
		},
		FnUpdate: func(*corev1.Secret) (*corev1.Secret, error) {
			return &corev1.Secret{}, nil
		},
	}
	err := createAppEnvConfigSecret(secretsClient, "test", nil)
	assert.Equal(t, err, nil)
}
