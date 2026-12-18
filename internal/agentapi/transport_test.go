package agentapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRejectsRedirectsAndURLCredentials(t *testing.T) {
	received := false
	destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received = true
		writer.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	client, err := New(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.PutMachine(context.Background(), Machine{}); err == nil {
		t.Fatal("redirect accepted")
	}
	if received {
		t.Fatal("inventory sent to redirect destination")
	}
	if _, err := New("https://user:password@example.invalid/agent/api"); err == nil {
		t.Fatal("URL credentials accepted")
	}
}
