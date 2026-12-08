package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var pushDigestLine = regexp.MustCompile(`^([a-f0-9]{40}): digest: (sha256:[a-f0-9]{64}) size: [0-9]+$`)
var cloudRunURLPattern = regexp.MustCompile(`^https://[a-z0-9-]+(?:\.[a-z0-9-]+)*\.run\.app$`)

func pushPreviewImage(ctx context.Context, runner commandRunner, config deployConfig) (string, error) {
	registry := config.region + "-docker.pkg.dev"
	repository := fmt.Sprintf("%s/%s/%s/onetrick", registry, config.projectID, config.artifactRepository)
	taggedImage := repository + ":" + config.imageTag
	if err := run(ctx, runner, "docker", "tag", "onetrick-preview:"+config.imageTag, taggedImage); err != nil {
		return "", err
	}
	if err := run(ctx, runner, "gcloud", "auth", "configure-docker", registry, "--quiet"); err != nil {
		return "", err
	}
	output, err := runner.Run(ctx, "docker", "push", taggedImage)
	if err != nil {
		return "", err
	}

	// The registry tag can be overwritten by another run. Use this push's digest.
	for line := range strings.SplitSeq(string(output), "\n") {
		match := pushDigestLine.FindStringSubmatch(strings.TrimSpace(line))
		if match != nil && match[1] == config.imageTag {
			return repository + "@" + match[2], nil
		}
	}
	return "", fmt.Errorf("docker push did not report a valid digest for %s", taggedImage)
}

func verifyPrivateService(ctx context.Context, runner commandRunner, config deployConfig, serviceName string) (string, error) {
	args := []string{serviceName, "--project=" + config.projectID, "--region=" + config.region, "--format=json"}
	output, err := runner.Run(ctx, "gcloud", append([]string{"run", "services", "describe"}, args...)...)
	if err != nil {
		return "", err
	}
	var service struct {
		Metadata struct {
			Annotations map[string]string
		}
		Status struct {
			URL string
		}
	}
	if err := json.Unmarshal(output, &service); err != nil {
		return "", fmt.Errorf("parse Cloud Run service: %w", err)
	}
	// Cloud Run enables the check by default when the annotation is absent.
	if disabled := service.Metadata.Annotations["run.googleapis.com/invoker-iam-disabled"]; disabled != "" && disabled != "false" {
		return "", fmt.Errorf("Cloud Run Invoker IAM check is not enabled on %s", serviceName)
	}
	if !cloudRunURLPattern.MatchString(service.Status.URL) {
		return "", fmt.Errorf("Cloud Run did not return a valid service URL for %s", serviceName)
	}

	output, err = runner.Run(ctx, "gcloud", append([]string{"run", "services", "get-iam-policy"}, args...)...)
	if err != nil {
		return "", err
	}
	var policy struct {
		Bindings []struct {
			Role    string
			Members []string
		}
	}
	if err := json.Unmarshal(output, &policy); err != nil {
		return "", fmt.Errorf("parse Cloud Run service IAM policy: %w", err)
	}
	for _, binding := range policy.Bindings {
		if slices.Contains(binding.Members, "allUsers") || slices.Contains(binding.Members, "allAuthenticatedUsers") {
			return "", fmt.Errorf("Cloud Run service %s has a public IAM binding for %s", serviceName, binding.Role)
		}
	}
	return service.Status.URL, nil
}
