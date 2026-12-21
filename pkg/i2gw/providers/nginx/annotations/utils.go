/*
Copyright 2025 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package annotations

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	providerir "github.com/kubernetes-sigs/ingress2gateway/pkg/i2gw/provider_intermediate"
)

// ingressForRule tracks the source of the ingress
func ingressForRule(sources []providerir.BackendSource) *networkingv1.Ingress {
	for _, source := range sources {
		if source.Ingress != nil {
			return source.Ingress
		}
	}
	// source.Ingress is nil
	return nil
}

// splitAndTrimCommaList splits a comma-separated string and trims whitespace from each part
func splitAndTrimCommaList(input string) []string {
	if input == "" {
		return nil
	}

	var result []string
	parts := strings.Split(input, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}

	return result
}

// Regular expression that captures the number and unit for NGINX size (example: used for client body size)
var nginxSizeRegex = regexp.MustCompile(`^(?i)(\d+)([bkmg]?)$`)

// convertNginxSizeToK8sQuantity converts nginx size format to Kubernetes resource.Quantity format.
// NGINX uses binary units (e.g. k = 2^10) while in Kubernetes, k = 1000 and Ki = 2^10.
func convertNginxSizeToK8sQuantity(nginxSize string) (string, error) {
	nginxSize = strings.TrimSpace(nginxSize)

	matches := nginxSizeRegex.FindStringSubmatch(nginxSize)
	if matches == nil {
		return "", fmt.Errorf("invalid nginx size format: %q", nginxSize)
	}

	number := matches[1]
	unit := matches[2]

	// Convert nginx unit to K8s Quantity unit
	switch strings.ToLower(unit) {
	case "b", "":
		return number, nil
	case "k":
		return number + "Ki", nil
	case "m":
		return number + "Mi", nil
	case "g":
		return number + "Gi", nil
	default:
		return "", fmt.Errorf("unsupported nginx size unit: %q", unit)
	}
}

var (
	nginxTimeRegex = regexp.MustCompile(`(\d+)(ms|[smhdwyM]|)`)
	nginxTimeUnits = map[string]time.Duration{
		"ms": time.Millisecond,
		"s":  time.Second,
		"m":  time.Minute,
		"h":  time.Hour,
		"d":  24 * time.Hour,
		"w":  7 * 24 * time.Hour,
		"M":  30 * 24 * time.Hour,
		"y":  365 * 24 * time.Hour,
	}
	nginxTimeUnitRanks = map[string]int{
		"ms": 0,
		"s":  1,
		"m":  2,
		"h":  3,
		"d":  4,
		"w":  5,
		"M":  6,
		"y":  7,
	}
)

// parseNginxTime converts an NGINX time value into a Gateway API Duration string.
func parseNginxTime(value string) (gatewayv1.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("empty timeout")
	}

	// A bare number is interpreted as seconds by NGINX
	if secs, err := strconv.ParseInt(value, 10, 64); err == nil {
		if secs < 0 {
			return "", fmt.Errorf("invalid nginx time format: %q", value)
		}
		return gatewayv1.Duration((time.Duration(secs) * time.Second).String()), nil
	}

	matches := nginxTimeRegex.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return "", fmt.Errorf("invalid nginx time format: %q", value)
	}

	var total time.Duration
	previousRank := 8
	position := 0
	for _, match := range matches {
		if strings.TrimSpace(value[position:match[0]]) != "" {
			return "", fmt.Errorf("invalid nginx time format: %q", value)
		}
		position = match[1]

		number, err := strconv.ParseInt(value[match[2]:match[3]], 10, 64)
		if err != nil {
			return "", fmt.Errorf("invalid nginx time format: %q", value)
		}

		unit := value[match[4]:match[5]]
		if unit == "" {
			unit = "s"
		}
		unitDuration, ok := nginxTimeUnits[unit]
		if !ok {
			return "", fmt.Errorf("unsupported nginx time unit %q in %q", unit, value)
		}
		unitRank := nginxTimeUnitRanks[unit]
		if unitRank > previousRank {
			return "", fmt.Errorf("nginx time units must be ordered from most to least significant")
		}
		previousRank = unitRank
		total += time.Duration(number) * unitDuration
	}
	if strings.TrimSpace(value[position:]) != "" {
		return "", fmt.Errorf("invalid nginx time format: %q", value)
	}

	if total < 0 {
		return "", fmt.Errorf("timeout must be >= 0")
	}

	return gatewayv1.Duration(total.String()), nil
}
