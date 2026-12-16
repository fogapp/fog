package apps

import (
	"strings"
	"testing"
)

// A volume's class and its place agree: libraries in Content, everything
// an app keeps for itself outside it.
func TestVolumeClassValidate(t *testing.T) {
	spec := func(v Volume) *AppSpec {
		v.Name, v.Mount = "v", "/v"
		return &AppSpec{Source: Source{Type: "image", Image: "x:1"}, Volumes: []Volume{v}}
	}
	for name, v := range map[string]Volume{
		"undeclared":              {},
		"state in Apps":           {Class: ClassState, Files: "Apps/Clerk/storage"},
		"blobs in Apps":           {Class: ClassBlobs, Files: "Apps/Clerk/files"},
		"blobs managed":           {Class: ClassBlobs},
		"cache in Apps":           {Class: ClassCache, Files: "Apps/Stream/cache"},
		"library in Content":      {Class: ClassLibrary, Files: "Content/Movies"},
		"library on a host":       {Class: ClassLibrary, Host: "/mnt/stock"},
		"undeclared Content":      {Files: "Content/TV"},
		"case-folded Content":     {Class: ClassLibrary, Files: "content/Music"},
		"Contents is not Content": {Class: ClassState, Files: "Contents/x"},
	} {
		if err := spec(v).Validate(); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		v    Volume
		want string
	}{
		"unknown class":    {Volume{Class: "media"}, "is not one of"},
		"library in Apps":  {Volume{Class: ClassLibrary, Files: "Apps/Documents"}, "belongs in Content"},
		"blobs in Content": {Volume{Class: ClassBlobs, Files: "Content/Clerk"}, "doesn't belong in Content"},
		"state in Content": {Volume{Class: ClassState, Files: "Content"}, "doesn't belong in Content"},
		"cache in Content": {Volume{Class: ClassCache, Files: "Content/cache"}, "doesn't belong in Content"},
	} {
		err := spec(c.v).Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestEffectiveClass(t *testing.T) {
	for v, want := range map[Volume]string{
		{}:                                     ClassState,
		{Files: "Apps/Clerk/files"}:            ClassState,
		{Files: "Content/Movies"}:              ClassLibrary,
		{Host: "/mnt/stock"}:                   ClassState,
		{Class: ClassBlobs, Files: "Apps/C/f"}: ClassBlobs,
		{Class: ClassCache}:                    ClassCache,
	} {
		if got := v.EffectiveClass(); got != want {
			t.Errorf("%+v: %q, want %q", v, got, want)
		}
	}
}

// A manifest that states a class sets it; one that doesn't keeps the
// operator's.
func TestMergeVolumesClass(t *testing.T) {
	current := []Volume{
		{Name: "files", Mount: "/f", Files: "Apps/Clerk/Files", Class: ClassBlobs},
		{Name: "cache", Mount: "/c", Files: "Apps/Clerk/cache"},
	}
	manifest := []Volume{
		{Name: "files", Mount: "/f"},
		{Name: "cache", Mount: "/c", Class: ClassCache},
	}
	got := mergeVolumes(manifest, current)
	if got[0].Class != ClassBlobs || got[0].Files != "Apps/Clerk/Files" {
		t.Errorf("files = %+v", got[0])
	}
	if got[1].Class != ClassCache {
		t.Errorf("cache = %+v", got[1])
	}
}

// An acknowledgement nothing binds any more goes; one still bound stays.
func TestPruneHostAcks(t *testing.T) {
	s := &AppSpec{
		Volumes: []Volume{
			{Name: "files", Mount: "/f", Files: "Content/Documents"},
			{Name: "pool", Mount: "/p", Host: "/mnt/tank"},
		},
		AcknowledgeHostAccess: []string{"Apps/Documents", "/mnt/tank/", "/mnt/old"},
	}
	s.PruneHostAcks()
	if len(s.AcknowledgeHostAccess) != 1 || s.AcknowledgeHostAccess[0] != "/mnt/tank/" {
		t.Errorf("acks = %v", s.AcknowledgeHostAccess)
	}
	s.Source = Source{Type: "image", Image: "x:1"}
	if err := s.Validate(); err != nil {
		t.Errorf("pruned spec refused: %v", err)
	}
}
