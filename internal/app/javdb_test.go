package app

import (
	"sync"
	"testing"

	"mgb-light/internal/config"
)

func TestJavDBAPIClientIsReused(t *testing.T) {
	application := &App{Config: config.Defaults()}
	application.Config.JavDB.AppBaseURL = "https://javdb.example/api"
	first := application.JavDBAPIClient()
	second := application.JavDBAPIClient()
	if first == nil || first != second {
		t.Fatal("JavDB App client was rebuilt, discarding the JWT cache")
	}
	var wait sync.WaitGroup
	clients := make([]any, 8)
	for index := 0; index < len(clients); index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			clients[index] = application.JavDBAPIClient()
		}(index)
	}
	wait.Wait()
	for _, client := range clients {
		if client != first {
			t.Fatal("concurrent access returned a different client instance")
		}
	}
}
