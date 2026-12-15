package aihelper

import "testing"

func TestModelsURLAppendsToBasePath(t *testing.T) {
	for _, tc := range []struct{ base, want string }{
		{"https://api.example.com/v1", "https://api.example.com/v1/models"},
		{"https://api.example.com/v1/chat/completions", "https://api.example.com/v1/models"},
		{"https://api.example.com", "https://api.example.com/models"},
		{"https://api.example.com/openai/deployments/x?api-version=2024", "https://api.example.com/openai/deployments/x/models?api-version=2024"},
	} {
		got, err := ModelsURL(tc.base)
		if err != nil || got != tc.want {
			t.Errorf("ModelsURL(%q) = %q, %v; want %q", tc.base, got, err, tc.want)
		}
	}
}
