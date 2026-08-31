package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"time"

	curl "github.com/chuhongliang/pitaya-curl"
)

type user struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func main() {
	client, err := curl.New(curl.Config{
		BaseURL: "https://api.example.com/v1",
		Timeout: 5 * time.Second,
		Headers: http.Header{"Accept": []string{"application/json"}},
	})
	if err != nil {
		log.Fatal(err)
	}

	var users []user
	response, err := client.Get(
		context.Background(),
		"users",
		curl.Query(url.Values{"page": []string{"1"}}),
		curl.BearerAuth("token"),
		curl.DecodeJSON(&users),
	)
	if err != nil {
		var requestErr *curl.Error
		if errors.As(err, &requestErr) {
			fmt.Printf("kind=%s status=%d retryable=%v\n", requestErr.Kind, requestErr.StatusCode, requestErr.Retryable)
		}
		log.Fatal(err)
	}
	fmt.Printf("request=%s status=%d users=%d\n", response.RequestID, response.StatusCode, len(users))
}
