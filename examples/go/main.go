// Minimal storage-kit example (Go).
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	_ "github.com/storage-kit/storage-kit/go/adapter/opendal"
	"github.com/storage-kit/storage-kit/go/storagekit"
)

func main() {
	path := "../config.yaml"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	f, err := os.Open(path)
	must(err)
	defer f.Close()

	cfg, err := storagekit.LoadConfig(f)
	must(err)
	store, err := storagekit.Open(cfg.Stores[cfg.Default])
	must(err)
	defer store.Close()

	ctx := context.Background()
	prefix := storagekit.NormalizeRoot(cfg.Stores[cfg.Default].Root)
	key := prefix + "examples/hello.txt"
	_, err = store.Put(ctx, key, strings.NewReader("hello storage-kit"))
	must(err)

	info, err := store.Stat(ctx, key)
	must(err)
	fmt.Printf("stat: key=%s size=%d capabilities=%d\n", info.Key, info.Size, len(store.Capabilities().List()))

	r, err := store.Get(ctx, key)
	must(err)
	body, err := io.ReadAll(r)
	must(err)
	must(r.Close())
	fmt.Printf("get: %s\n", string(body))

	page, err := store.List(ctx, prefix+"examples/")
	must(err)
	for _, it := range page.Items {
		fmt.Printf("list: %s (%d bytes)\n", it.Key, it.Size)
	}

	must(store.Delete(ctx, key))
	fmt.Println("deleted:", key)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
