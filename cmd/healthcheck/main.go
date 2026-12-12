// Command healthcheck probes the gallery server in a shell-free container.
package main

import (
	"net"
	"net/http"
	"os"
	"time"
)

func main() {
	host, port := os.Getenv("LISTEN_HOST"), os.Getenv("PORT")
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if port == "" {
		port = "8080"
	}
	client := &http.Client{
		Timeout:       4 * time.Second,
		Transport:     &http.Transport{}, // Never send a local probe via an HTTP proxy.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/api/ready")
	if err != nil {
		os.Exit(1)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		os.Exit(1)
	}
}
