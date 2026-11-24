package api

// GET /api/sessions/{id}/fs/stat?path= — file metadata for the viewer's info
// popover: size, type, permissions, owner, and the four timestamps (birth /
// access / modify / change). Birth time comes from statx and is null when the
// filesystem doesn't record it.

import (
	"net/http"
	"os"
	"os/user"
	"strconv"
)

type fileTimes struct {
	Birth  *float64 `json:"birth"`  // creation (statx btime); nil if unsupported
	Access *float64 `json:"access"` // atime (often relatime-coarse)
	Modify *float64 `json:"modify"` // mtime: content last written
	Change *float64 `json:"change"` // ctime: content or metadata (perm/owner/rename) changed
	Inode  uint64   `json:"-"`
	Nlink  uint64   `json:"-"`
	UID    *uint32  `json:"-"`
	GID    *uint32  `json:"-"`
}

func fsStat(d Deps, w http.ResponseWriter, r *http.Request) {
	s := resolveOwned(d, w, r)
	if s == nil {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		writeErr(w, http.StatusUnprocessableEntity, "path required")
		return
	}
	target, ok := filesResolve(w, s.Cwd, rel)
	if !ok {
		return
	}
	li, err := os.Lstat(target)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	resp := map[string]any{
		"path": rel,
		"abs":  target,
		"size": li.Size(),
		"mode": li.Mode().String(),
		"perm": "0" + strconv.FormatUint(uint64(li.Mode().Perm()), 8),
	}
	switch {
	case li.Mode()&os.ModeSymlink != 0:
		resp["type"] = "symlink"
		if t, err := os.Readlink(target); err == nil {
			resp["link_target"] = t
		}
	case li.IsDir():
		resp["type"] = "dir"
	default:
		resp["type"] = "file"
	}
	ft := statTimes(target, li)
	resp["times"] = ft
	resp["inode"] = ft.Inode
	resp["nlink"] = ft.Nlink
	if ft.UID != nil {
		uid := strconv.FormatUint(uint64(*ft.UID), 10)
		resp["owner"] = uid
		if u, err := user.LookupId(uid); err == nil {
			resp["owner"] = u.Username
		}
	}
	if ft.GID != nil {
		gid := strconv.FormatUint(uint64(*ft.GID), 10)
		resp["group"] = gid
		if g, err := user.LookupGroupId(gid); err == nil {
			resp["group"] = g.Name
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func fptr(v float64) *float64 { return &v }
