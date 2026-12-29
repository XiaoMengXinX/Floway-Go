package azure

import "testing"

func TestEndpointHelpersPreserveQueryAndFragment(t *testing.T) {
	cases := []struct {
		name string
		got  func() (string, error)
		want string
	}{
		{
			name: "resource root",
			got:  func() (string, error) { return ResourceRootURL("https://r.openai.azure.com/openai/v1?a=1#h") },
			want: "https://r.openai.azure.com/?a=1#h",
		},
		{
			name: "openai v1 base",
			got:  func() (string, error) { return OpenAIV1BaseURL("https://r.openai.azure.com/openai/v1?a=1#h") },
			want: "https://r.openai.azure.com/openai/v1?a=1#h",
		},
		{
			name: "anthropic base",
			got:  func() (string, error) { return AnthropicBaseURL("https://r.openai.azure.com/openai/v1?a=1#h") },
			want: "https://r.services.ai.azure.com/anthropic?a=1#h",
		},
		{
			name: "openai v1 url",
			got:  func() (string, error) { return OpenAIV1URL("https://r.openai.azure.com/openai/v1?a=1#h", "", "") },
			want: "https://r.openai.azure.com/openai/v1?a=1#h",
		},
		{
			name: "normalized host port and credentials",
			got: func() (string, error) {
				return AnthropicBaseURL("https://user:pw@R.OpenAI.Azure.com:443/openai/v1?a=1#h")
			},
			want: "https://user:pw@r.services.ai.azure.com/anthropic?a=1#h",
		},
		{
			name: "non-default port",
			got: func() (string, error) {
				return OpenAIV1BaseURL("https://user:pw@R.OpenAI.Azure.com:8443/openai/v1?a=1#h")
			},
			want: "https://user:pw@r.openai.azure.com:8443/openai/v1?a=1#h",
		},
		{
			name: "resource root with non-default port",
			got: func() (string, error) {
				return ResourceRootURL("https://user:pw@R.OpenAI.Azure.com:8443/openai/v1?a=1#h")
			},
			want: "https://user:pw@r.openai.azure.com:8443/?a=1#h",
		},
		{
			name: "audio transcription drops query and fragment",
			got: func() (string, error) {
				return DeploymentScopedOpenAIAudioTranscriptionURL("https://r.openai.azure.com/openai/v1?a=1#h", "dep")
			},
			want: "https://r.openai.azure.com/openai/deployments/dep/audio/transcriptions?api-version=2025-04-01-preview",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.got()
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
