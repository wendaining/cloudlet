package containers

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestDataVolumeNameIsStableAndBounded(t *testing.T) {
	first := DataVolumeName("instance", "project", "web")
	second := DataVolumeName("instance", "project", "web")
	if first != second {
		t.Fatalf("DataVolumeName is not deterministic: %q != %q", first, second)
	}
	if len(first) > maxIdentifierLength || !strings.HasPrefix(first, "cloudlet-vol-") {
		t.Fatalf("DataVolumeName = %q", first)
	}
	if other := DataVolumeName("instance", "project", "other"); other == first {
		t.Fatalf("different containers share volume name %q", first)
	}
	if err := validateIdentifier("data volume", "name", first); err != nil {
		t.Fatal(err)
	}
}

func TestValidateDataVolume(t *testing.T) {
	valid := DataVolume{Name: DataVolumeName("instance", "project", "web"), MountPath: "/data", Directory: "state"}
	if err := ValidateDataVolume(valid, "1000:1000"); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		volume DataVolume
		user   string
	}{
		"root mount":        {DataVolume{Name: valid.Name, MountPath: "/", Directory: "state"}, "1000:1000"},
		"relative mount":    {DataVolume{Name: valid.Name, MountPath: "data", Directory: "state"}, "1000:1000"},
		"unclean mount":     {DataVolume{Name: valid.Name, MountPath: "/data/../data", Directory: "state"}, "1000:1000"},
		"nested directory":  {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "a/b"}, "1000:1000"},
		"dot directory":     {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "."}, "1000:1000"},
		"non numeric user":  {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "state"}, "pwuser"},
		"root user":         {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "state"}, "0:1000"},
		"root group":        {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "state"}, "1000:0"},
		"missing group":     {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "state"}, "1000"},
		"invalid volume":    {DataVolume{Name: "", MountPath: "/data", Directory: "state"}, "1000:1000"},
		"invalid directory": {DataVolume{Name: valid.Name, MountPath: "/data", Directory: "a\\b"}, "1000:1000"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if err := ValidateDataVolume(test.volume, test.user); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("ValidateDataVolume() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestValidateReadOnlyDataVolume(t *testing.T) {
	valid := DataVolume{Name: DataVolumeName("instance", "project", "reader"), MountPath: "/read", Directory: "state", ReadOnly: true}
	if err := ValidateDataVolume(valid, "pwuser"); err != nil {
		t.Fatalf("read-only volume requires no numeric user: %v", err)
	}
	for name, volume := range map[string]DataVolume{
		"root mount":       {Name: valid.Name, MountPath: "/", Directory: "state", ReadOnly: true},
		"relative mount":   {Name: valid.Name, MountPath: "read", Directory: "state", ReadOnly: true},
		"nested directory": {Name: valid.Name, MountPath: "/read", Directory: "a/b", ReadOnly: true},
		"missing name":     {MountPath: "/read", Directory: "state", ReadOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateDataVolume(volume, "pwuser"); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("ValidateDataVolume() = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestReadOnlyVolumeCreateOptions(t *testing.T) {
	spec := validSpec()
	spec.DataVolume = &DataVolume{
		Name: DataVolumeName("instance", "project", "writer"), MountPath: "/read", Directory: "state", ReadOnly: true,
	}
	options, err := spec.createOptions()
	if err != nil {
		t.Fatal(err)
	}
	if len(options.HostConfig.Mounts) != 1 {
		t.Fatalf("mounts = %+v, want one volume", options.HostConfig.Mounts)
	}
	mount := options.HostConfig.Mounts[0]
	if mount.Source != spec.DataVolume.Name || mount.Target != "/read" || !mount.ReadOnly {
		t.Fatalf("read-only mount = %+v", mount)
	}
	if mount.VolumeOptions == nil || mount.VolumeOptions.Subpath != "state" || !mount.VolumeOptions.NoCopy {
		t.Fatalf("volume options = %+v, want subpath state and no copy", mount.VolumeOptions)
	}

	writable := validSpec()
	writable.User = "101:101"
	writable.DataVolume = &DataVolume{Name: spec.DataVolume.Name, MountPath: "/data", Directory: "state"}
	options, err = writable.createOptions()
	if err != nil {
		t.Fatal(err)
	}
	mount = options.HostConfig.Mounts[0]
	if mount.ReadOnly || mount.VolumeOptions.Subpath != "" {
		t.Fatalf("writable mount = %+v, want writable without subpath", mount)
	}
}

func TestReadOnlyVolumeIsNotCreatedOrRemoved(t *testing.T) {
	adapter := &Adapter{}
	volume := DataVolume{Name: DataVolumeName("instance", "project", "writer"), MountPath: "/read", Directory: "state", ReadOnly: true}
	if _, err := adapter.EnsureDataVolume(context.Background(), Ownership{}, volume); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("EnsureDataVolume() = %v, want fs.ErrInvalid", err)
	}
	if err := adapter.RemoveDataVolume(context.Background(), Ownership{}, volume); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("RemoveDataVolume() = %v, want fs.ErrInvalid", err)
	}
}

func TestObservationVolumeMounted(t *testing.T) {
	volume := DataVolume{Name: "cloudlet-vol-test", MountPath: "/data", Directory: "state"}
	observation := Observation{WritableVolumes: map[string]string{"/data": volume.Name}}
	if !observation.VolumeMounted(volume) {
		t.Fatal("writable volume was not observed")
	}
	volume.ReadOnly = true
	if observation.VolumeMounted(volume) {
		t.Fatal("writable mount satisfied a read-only declaration")
	}
	observation.ReadOnlyVolumes = map[string]string{"/data": volume.Name}
	if !observation.VolumeMounted(volume) {
		t.Fatal("read-only volume was not observed")
	}
}
