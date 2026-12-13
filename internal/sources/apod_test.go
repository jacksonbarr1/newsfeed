package sources

import "testing"

func TestAPODThumb(t *testing.T) {
	hd := "https://assets.science.nasa.gov/content/dam/science/cds/apod/apod/2026/december/X_6000.jpg"
	want := "https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/december/X_6000.jpg?w=200&h=200&fit=clip"
	if got := apodThumb(hd); got != want {
		t.Errorf("apodThumb = %q", got)
	}
	for _, v := range []string{"", "https://www.youtube.com/embed/abc", "https://assets.science.nasa.gov/content/dam/x/clip.mp4"} {
		if got := apodThumb(v); got != "" {
			t.Errorf("apodThumb(%q) = %q, want empty", v, got)
		}
	}
}
