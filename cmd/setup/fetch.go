package main

// Takes a module's program out of its publisher's image, from any public
// registry, without Docker. Every part is checked against its fingerprint,
// starting from the one the owner signed.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	// the most a manifest or an image's settings may be
	maxDocument = 1 << 20
	// the most one layer and one program may be
	maxLayer   = 300 << 20
	maxProgram = 200 << 20
	manifests  = "application/vnd.oci.image.index.v1+json," +
		"application/vnd.oci.image.manifest.v1+json," +
		"application/vnd.docker.distribution.manifest.list.v2+json," +
		"application/vnd.docker.distribution.manifest.v2+json"
)

// an image named by its fingerprint: a registry's name, a path, a sha256
var imageRef = regexp.MustCompile(`^([a-z0-9-]+(?:\.[a-z0-9-]+)+(?::\d+)?)` +
	`/([a-z0-9._/-]+)@(sha256:[0-9a-f]{64})$`)

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Platform  struct {
		OS   string `json:"os"`
		Arch string `json:"architecture"`
	} `json:"platform"`
}

type manifest struct {
	Manifests []descriptor `json:"manifests"`
	Config    descriptor   `json:"config"`
	Layers    []descriptor `json:"layers"`
}

// registry reads one repository, signing in as nobody where it is asked to.
type registry struct {
	client *http.Client
	base   string
	token  string
}

var challengePart = regexp.MustCompile(`(\w+)="([^"]*)"`)

// signIn gets the pass a registry gives anyone, as its refusal says how.
func (r *registry) signIn(ctx context.Context, said string) error {
	at, ask := "", url.Values{}
	for _, m := range challengePart.FindAllStringSubmatch(said, -1) {
		if m[1] == "realm" {
			at = m[2]
		} else if m[1] == "service" || m[1] == "scope" {
			ask.Set(m[1], m[2])
		}
	}
	if !strings.HasPrefix(at, "https://") {
		return errors.New("the registry asks for a sign-in")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		at+"?"+ask.Encode(), nil)
	if err != nil {
		return err
	}
	res, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var got struct {
		Token  string `json:"token"`
		Access string `json:"access_token"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(
		io.LimitReader(res.Body, maxDocument)).Decode(&got) != nil {
		return errors.New("the publisher's image is not public")
	}
	if r.token = got.Token; r.token == "" {
		r.token = got.Access
	}
	return nil
}

func (r *registry) get(ctx context.Context, what, accept string) (
	io.ReadCloser, error,
) {
	for again := false; ; again = true {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			r.base+what, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if r.token != "" {
			req.Header.Set("Authorization", "Bearer "+r.token)
		}
		res, err := r.client.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode == http.StatusOK {
			return res.Body, nil
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized || again {
			return nil, fmt.Errorf("the publisher's image cannot be "+
				"downloaded (%s): is it public?", res.Status)
		}
		said := res.Header.Get("WWW-Authenticate")
		if err := r.signIn(ctx, said); err != nil {
			return nil, err
		}
	}
}

// document reads a small part and checks it is the one named.
func (r *registry) document(ctx context.Context, what, digest, accept string,
	into any,
) error {
	body, err := r.get(ctx, what+digest, accept)
	if err != nil {
		return err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, maxDocument))
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(b); "sha256:"+hex.EncodeToString(sum[:]) != digest {
		return errors.New("the image is not the one signed")
	}
	return json.Unmarshal(b, into)
}

// fetchProgram writes to file the program an image starts, for this
// computer's processor.
func fetchProgram(ctx context.Context, client *http.Client, ref, file string,
) error {
	m := imageRef.FindStringSubmatch(ref)
	if m == nil {
		return errors.New("the catalogue names no image by its fingerprint")
	}
	host := m[1]
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	r := &registry{client: client, base: "https://" + host + "/v2/" + m[2]}
	var top manifest
	if err := r.document(ctx, "/manifests/", m[3], manifests,
		&top); err != nil {
		return err
	}
	if len(top.Manifests) > 0 {
		one := ""
		for _, d := range top.Manifests {
			if d.Platform.OS == "linux" && d.Platform.Arch == runtime.GOARCH {
				one = d.Digest
			}
		}
		if one == "" {
			return errors.New("the publisher has no program for this " +
				"computer's processor")
		}
		top = manifest{}
		if err := r.document(ctx, "/manifests/", one, manifests,
			&top); err != nil {
			return err
		}
	}
	var image struct {
		Config struct {
			Entrypoint []string `json:"Entrypoint"`
		} `json:"config"`
	}
	if err := r.document(ctx, "/blobs/", top.Config.Digest, "",
		&image); err != nil {
		return err
	}
	if len(image.Config.Entrypoint) == 0 {
		return errors.New("the image names no program to start")
	}
	want := strings.TrimPrefix(path.Clean(image.Config.Entrypoint[0]), "/")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	// the last layer that has the file is the one that counts
	for i := len(top.Layers) - 1; i >= 0; i-- {
		found, err := r.extract(ctx, top.Layers[i], want, file+".new")
		if err != nil {
			os.Remove(file + ".new")
			return err
		}
		if found {
			// the application's user runs it
			return errors.Join(os.Chmod(file+".new", 0o755),
				os.Rename(file+".new", file))
		}
	}
	return errors.New("the image does not hold the program it names")
}

// extract writes the file wanted out of one layer, if it is in it. The layer
// is read to its end, so that all of it is checked.
func (r *registry) extract(ctx context.Context, layer descriptor,
	want, file string,
) (bool, error) {
	if !strings.HasSuffix(layer.MediaType, "gzip") {
		return false, errors.New("the image is packed in a way this " +
			"computer does not read")
	}
	body, err := r.get(ctx, "/blobs/"+layer.Digest, "")
	if err != nil {
		return false, err
	}
	defer body.Close()
	sum := sha256.New()
	raw := io.TeeReader(io.LimitReader(body, maxLayer), sum)
	zipped, err := gzip.NewReader(raw)
	if err != nil {
		return false, err
	}
	found := false
	for files := tar.NewReader(zipped); ; {
		h, err := files.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return false, err
		}
		if strings.TrimPrefix(path.Clean(h.Name), "/") != want ||
			h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxProgram {
			return false, errors.New("the program is too large")
		}
		out, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return false, err
		}
		_, err = io.Copy(out, files)
		if err = errors.Join(err, out.Close()); err != nil {
			return false, err
		}
		found = true
	}
	if _, err := io.Copy(io.Discard, raw); err != nil {
		return false, err
	}
	if "sha256:"+hex.EncodeToString(sum.Sum(nil)) != layer.Digest {
		return false, errors.New("the image is not the one signed")
	}
	return found, nil
}
