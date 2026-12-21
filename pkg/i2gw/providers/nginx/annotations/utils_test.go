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
	"testing"

	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestParseNginxTime(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		value   string
		want    gatewayv1.Duration
		wantErr bool
	}{
		{name: "seconds with unit", value: "30s", want: "30s"},
		{name: "bare number is seconds", value: "60", want: "1m0s"},
		{name: "minutes", value: "1m", want: "1m0s"},
		{name: "combined units", value: "1m30s", want: "1m30s"},
		{name: "combined units with whitespace", value: "1h 30m", want: "1h30m0s"},
		{name: "padded whitespace", value: "  45s  ", want: "45s"},
		{name: "hours", value: "1h", want: "1h0m0s"},
		{name: "milliseconds", value: "500ms", want: "500ms"},
		{name: "days normalized", value: "1d", want: "24h0m0s"},
		{name: "months normalized", value: "1M", want: "720h0m0s"},
		{name: "years normalized", value: "1y", want: "8760h0m0s"},
		{
			name:  "large combination in descending order",
			value: "1y 2M 3w 4d 5h 6m 7s 8ms",
			want:  "10805h6m7.008s",
		},
		{name: "empty value", value: "", wantErr: true},
		{name: "whitespace only", value: "   ", wantErr: true},
		{name: "zero seconds", value: "0", want: "0s"},
		{name: "zero with unit", value: "0s", want: "0s"},
		{name: "negative", value: "-5s", wantErr: true},
		{name: "units out of order", value: "30s1m", wantErr: true},
		{name: "invalid unit", value: "10x", wantErr: true},
		{name: "decimal not supported", value: "1.5s", wantErr: true},
		{name: "unit without number", value: "s", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseNginxTime(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseNginxTime() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got != tt.want {
				t.Errorf("parseNginxTime() = %q, want %q", got, tt.want)
			}
		})
	}
}
