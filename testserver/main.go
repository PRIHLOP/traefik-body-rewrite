package main

import (
	"encoding/json"
	"net/http"
)

func handler(w http.ResponseWriter, r *http.Request) {
	resp := map[string]string{
		"logo":       "https://origin/images/logo.png",
		"background": "https://origin/images/bg.png",
		"foreground": "https://origin/images/picture.png",
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func main() {
	http.HandleFunc("/", handler)
	http.ListenAndServe(":8080", nil)
}
