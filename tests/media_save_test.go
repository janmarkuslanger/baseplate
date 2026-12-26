package tests

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestSaveWithDeletedMedia(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	u := uploadPNG(t, c, "logo.png", 100)
	if res, _ := c.deleteMedia(u); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	data := map[string]any{"title": "Team", "slug": "team", "seo": map[string]any{"ogImage": u}}
	res, body := c.save("page", "draft", data)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, strings.TrimPrefix(u, "/media/")+"“ gibt es in der Medienbibliothek nicht") {
		t.Errorf("save: %d, want 422 naming the file", res.StatusCode)
	}
}

// Whichever comes first wins: the other one is refused.
func TestConcurrentSaveAndDeleteOfMedia(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	for i := range 20 {
		u := uploadPNG(t, c, "race.png", int64(100+i))
		var saved, deleted int
		var wg sync.WaitGroup
		wg.Go(func() {
			res, _ := c.save("page", "draft", map[string]any{"title": "T", "slug": fmt.Sprintf("p%d", i), "seo": map[string]any{"ogImage": u}})
			saved = res.StatusCode
		})
		wg.Go(func() {
			res, _ := c.deleteMedia(u)
			deleted = res.StatusCode
		})
		wg.Wait()
		saveWon := saved == http.StatusSeeOther && deleted == http.StatusConflict
		deleteWon := saved == http.StatusUnprocessableEntity && deleted == http.StatusSeeOther
		if !saveWon && !deleteWon {
			t.Errorf("round %d: save %d, delete %d", i, saved, deleted)
		}
	}
}

// A file name no file system accepts is an invalid value, not a failure.
func TestSaveWithImpossibleMediaName(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	for _, name := range []string{strings.Repeat("a", 300) + ".png", "a%00.png"} {
		res, _ := c.save("page", "draft", map[string]any{"title": "T", "slug": "t", "seo": map[string]any{"ogImage": "/media/" + name}})
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%.20s: %d, want 422", name, res.StatusCode)
		}
	}
}
