package gitreceive

import (
	"context"
	"fmt"
	"time"

	"github.com/drycc/builder/pkg/k8s"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/wait"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

func imagebuilderJobName(appName, shortSha string) string {
	uid := uuid.New().String()[:8]
	// NOTE(bacongobbler): pod names cannot exceed 63 characters in length, so we truncate
	// the application name to stay under that limit when adding all the extra metadata to the name
	if len(appName) > 33 {
		appName = appName[:33]
	}
	return fmt.Sprintf("imagebuild-%s-%s-%s", appName, shortSha, uid)
}

// waitForPod waits for a pod in state running, succeeded or failed
func waitForPod(pw *k8s.PodWatcher, jobName string, ticker, interval, timeout time.Duration) error {
	var lastPod *corev1.Pod
	condition := func(pod *corev1.Pod) (bool, error) {
		lastPod = pod
		if pod.Status.Phase == corev1.PodSucceeded {
			return true, nil
		}
		if pod.Status.Phase == corev1.PodFailed {
			if err := checkImagebuilderPodStatus(pod); err != nil {
				return true, err
			}
			return true, fmt.Errorf("giving up; pod went into failed status: \n[%s]:%s", pod.Status.Reason, pod.Status.Message)
		}
		if err := checkImagebuilderPodStartupStatus(pod, false); err != nil {
			return true, err
		}
		if pod.Status.Phase == corev1.PodRunning {
			gatewayStatus := imagebuilderInitContainerStatus(pod, gatewayContainerName)
			if imagebuilderStartupProbePending(gatewayStatus) {
				return false, nil
			}
			return true, nil
		}
		return false, nil
	}

	quit := progress("...", ticker)
	err := waitForPodCondition(pw, jobName, condition, interval, timeout)
	quit <- true
	<-quit
	if err != nil && lastPod != nil {
		if startupErr := checkImagebuilderPodStartupStatus(lastPod, true); startupErr != nil {
			return startupErr
		}
	}
	return err
}

// waitForPodEnd waits for a pod in state succeeded or failed
func waitForPodEnd(pw *k8s.PodWatcher, jobName string, interval, timeout time.Duration) error {
	condition := func(pod *corev1.Pod) (bool, error) {
		if pod.Status.Phase == corev1.PodSucceeded {
			return true, nil
		}
		if pod.Status.Phase == corev1.PodFailed {
			return true, nil
		}
		return false, nil
	}

	return waitForPodCondition(pw, jobName, condition, interval, timeout)
}

func waitForPodCondition(pw *k8s.PodWatcher, jobName string, condition func(pod *corev1.Pod) (bool, error),
	interval, timeout time.Duration,
) error {
	return wait.PollUntilContextTimeout(context.Background(), interval, timeout, true, func(context.Context) (done bool, err error) {
		selector := labels.Set{
			"job-name": jobName,
			"heritage": "drycc",
		}.AsSelector()
		pods, err := pw.Store.List(selector)
		if err != nil || len(pods) == 0 {
			return false, nil
		}
		done, err = condition(pods[0])
		if err != nil {
			return false, err
		}
		if done {
			return true, nil
		}
		return false, nil
	})
}

func progress(msg string, interval time.Duration) chan bool {
	tick := time.NewTicker(interval)
	quit := make(chan bool)
	go func() {
		for {
			select {
			case <-quit:
				close(quit)
				return
			case <-tick.C:
				fmt.Println(msg)
			}
		}
	}()
	return quit
}

func createAppEnvConfigSecret(secretsClient typedcorev1.SecretInterface, secretName string, env map[string]any) error {
	newSecret := new(corev1.Secret)
	newSecret.Name = secretName
	newSecret.Type = corev1.SecretTypeOpaque
	newSecret.Data = make(map[string][]byte)
	for k, v := range env {
		newSecret.Data[k] = []byte(fmt.Sprintf("%v", v))
	}
	if _, err := secretsClient.Create(context.TODO(), newSecret, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			_, err = secretsClient.Update(context.TODO(), newSecret, metav1.UpdateOptions{})
			return err
		}
		return err
	}
	return nil
}
