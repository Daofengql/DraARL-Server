package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestStartWithListenerAndStopAcceptingDrainsInFlight(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	started := make(chan struct{})
	release := make(chan struct{})
	engine.GET("/slow", func(c *gin.Context) {
		close(started)
		<-release
		c.String(http.StatusOK, "drained")
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{engine: engine}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.StartWithListener(ln)
	}()

	respErr := make(chan error, 1)
	respBody := make(chan string, 1)
	respClose := make(chan bool, 1)
	go func() {
		client := &http.Client{
			Transport: &http.Transport{DisableKeepAlives: false},
		}
		defer client.CloseIdleConnections()
		resp, reqErr := client.Get("http://" + ln.Addr().String() + "/slow")
		if reqErr != nil {
			respErr <- reqErr
			return
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			respErr <- readErr
			return
		}
		respBody <- string(data)
		respClose <- resp.Close
		respErr <- nil
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight request never reached handler")
	}

	if err := srv.StopAccepting(); err != nil {
		t.Fatalf("StopAccepting failed: %v", err)
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("StartWithListener returned unexpected error after StopAccepting: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("StartWithListener did not return after StopAccepting")
	}

	// Verify idempotent second call.
	if err := srv.StopAccepting(); err != nil {
		t.Fatalf("second StopAccepting failed: %v", err)
	}

	close(release)
	if err := <-respErr; err != nil {
		t.Fatalf("in-flight request failed: %v", err)
	}
	if got := <-respBody; got != "drained" {
		t.Fatalf("unexpected response body: %q", got)
	}
	if !<-respClose {
		t.Fatal("expected Connection: close on in-flight keep-alive response after StopAccepting")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}
