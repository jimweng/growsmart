package main

import (
	"log"
	"net/http"
	"os"

	"github.com/jimweng/growsmart/internal/db"
	"github.com/jimweng/growsmart/internal/handler"
)

// noCache tells the browser and any CDN (Cloudflare) in front of us not to cache
// static assets — without it, deploys can sit invisible behind a stale edge cache
// for hours since web/app.js has no version-busting filename.
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		next.ServeHTTP(w, r)
	})
}

func main() {
	database, err := db.Connect()
	if err != nil {
		log.Fatalf("db connect: %v", err)
	}
	if err := database.Migrate(); err != nil {
		log.Fatalf("db migrate: %v", err)
	}

	h := handler.New(database)
	mux := http.NewServeMux()
	h.Register(mux)

	fs := http.FileServer(http.Dir("web"))
	mux.Handle("/", noCache(fs))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8090"
	}
	addr := ":" + port
	log.Printf("GrowSmart running at http://localhost%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
