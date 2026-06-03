package auth

import "testing"

func TestNormalizeContainerName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "plain container", input: "my-container", want: "my-container"},
		{name: "trim spaces", input: "  app  ", want: "app"},
		{name: "empty", input: "   ", wantErr: true},
		{name: "contains slash", input: "app/dev", wantErr: true},
		{name: "contains backslash", input: "app\\dev", wantErr: true},
		{name: "contains spaces", input: "my app", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeContainerName(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got none (value=%q)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAllowAllAuthorizer(t *testing.T) {
	var a AllowAllAuthorizer
	if err := a.Authorize(t.Context(), Request{ContainerName: "demo"}); err != nil {
		t.Fatalf("expected allow-all authorizer to permit request, got error: %v", err)
	}
}
