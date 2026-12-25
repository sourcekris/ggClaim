//go:build windows

package epic

import "testing"

func TestLauncherURI(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://store.epicgames.com/en-US/p/sea-of-stars-sunset-edition-c9cf97", "com.epicgames.launcher://store/p/sea-of-stars-sunset-edition-c9cf97"},
		{"https://store.epicgames.com/p/sea-of-stars-sunset-edition-c9cf97?lang=en-US", "com.epicgames.launcher://store/p/sea-of-stars-sunset-edition-c9cf97"},
		{"https://store.epicgames.com/en-US/bundles/fallout-classic-collection", "com.epicgames.launcher://store/bundles/fallout-classic-collection"},
		{"https://store.epicgames.com/en-US/free-games", "com.epicgames.launcher://store/free-games"},
		{"", "com.epicgames.launcher://store/free-games"},
	}

	for _, tc := range cases {
		if got := LauncherURI(tc.in); got != tc.want {
			t.Errorf("LauncherURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	t.Logf("Epic Games Launcher installed on this host: %v", LauncherInstalled())
}
