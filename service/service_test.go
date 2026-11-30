// -*- Mode: Go; indent-tabs-mode: t -*-

/*
 * Copyright 2023-2025 Canonical Ltd.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License version 3 as
 * published by the Free Software Foundation.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <http://www.gnu.org/licenses/>.
 *
 */

package service_test

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/canonical/fetch-service/glob"
	"github.com/canonical/fetch-service/secrets"
	. "gopkg.in/check.v1"

	"github.com/canonical/fetch-service/control"
	. "github.com/canonical/fetch-service/inspectors/common"
	"github.com/canonical/fetch-service/metadata"
	"github.com/canonical/fetch-service/metadata/digests"
	"github.com/canonical/fetch-service/metadata/opinions"
	"github.com/canonical/fetch-service/proxy"
	"github.com/canonical/fetch-service/service"
	"github.com/canonical/fetch-service/service/config"
	"github.com/canonical/fetch-service/service/fetchctl"
	"github.com/canonical/fetch-service/service/messages"
	"github.com/canonical/fetch-service/session"
	"github.com/canonical/fetch-service/testutils"
	"github.com/canonical/fetch-service/version"
)

func Test(t *testing.T) { TestingT(t) }

type serviceSuite struct {
	ch          chan any
	proxyPort   int
	controlPort int
	controlAuth string
}

func (t *serviceSuite) SetUpTest(c *C) {
}

func (t *serviceSuite) TearDownTest(c *C) {
}

var _ = Suite(&serviceSuite{})

const (
	inspectorsConfigFile = "inspectors.yaml"
)

// Check if the proxy and control API are created with the correct port number.
func (t *serviceSuite) TestProxyPort(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	restorer = service.MockNewControlServer(func(port int, ch chan interface{}, creds string) *control.Server {
		t.controlPort = port
		return &control.Server{}
	})
	defer restorer()

	svc, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, IsNil)
	c.Assert(svc, FitsTypeOf, &service.Service{})
	c.Assert(t.proxyPort, Equals, 1337)
	c.Assert(t.controlPort, Equals, 7331)
}

func (t *serviceSuite) TestProxyStartError(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		return nil, errors.New("proxy start error")
	})
	defer restorer()

	restorer = service.MockNewControlServer(func(port int, ch chan interface{}, creds string) *control.Server {
		t.controlPort = port
		return &control.Server{}
	})
	defer restorer()

	_, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, ErrorMatches, "proxy start error")
}

func (t *serviceSuite) TestFetchctlServerCrash(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	var fctl *fetchctl.Server
	restorer = service.MockNewFetchctlServer(func(ch chan interface{}) *fetchctl.Server {
		fctl = fetchctl.NewServer(ch)
		return fctl
	})
	defer restorer()

	svc, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)
	c.Assert(svc.Alive(), Equals, true)

	err = fctl.Stop() // config server crashes
	c.Assert(err, IsNil)
	time.Sleep(2 * time.Second)
	c.Assert(svc.Alive(), Equals, false)
}

func (t *serviceSuite) TestControlServerCrash(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	var ctl *control.Server
	restorer = service.MockNewControlServer(func(port int, ch chan interface{}, creds string) *control.Server {
		ctl = control.NewServer(port, ch, creds)
		return ctl
	})
	defer restorer()

	svc, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)
	c.Assert(svc.Alive(), Equals, true)
	defer svc.Stop() // nolint:errcheck

	err = ctl.Stop() // control server crashes
	c.Assert(err, IsNil)
	time.Sleep(2 * time.Second)
	c.Assert(svc.Alive(), Equals, false)
}

func (t *serviceSuite) TestHTTPProxyCrash(c *C) {
	var px *proxy.HTTPProxy
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		var err error
		px, err = proxy.NewHTTPProxy(port, spool, cert, key, ch)
		return px, err
	})
	defer restorer()

	dir := c.MkDir()

	certPath := filepath.Join(dir, "cert")
	err := os.WriteFile(certPath, testutils.ProxyCert, 0644)
	c.Assert(err, IsNil)

	keyPath := filepath.Join(dir, "key")
	err = os.WriteFile(keyPath, testutils.ProxyKey, 0644)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	opt := service.Options{
		ProxyPort:   1337,
		ControlPort: 7331,
		CertPath:    certPath,
		KeyPath:     keyPath,
		Config:      confDir,
	}

	svc, err := service.New(&opt)
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)
	c.Assert(svc.Alive(), Equals, true)
	defer svc.Stop() // nolint:errcheck

	err = px.Stop() // proxy crashes
	c.Assert(err, IsNil)
	time.Sleep(2 * time.Second)
	c.Assert(svc.Alive(), Equals, false)
}

func (t *serviceSuite) TestServiceEntombment(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	svc, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)

	c.Assert(svc.Alive(), Equals, true)

	err = svc.Stop()
	c.Assert(err, IsNil)

	c.Assert(svc.Alive(), Equals, false)
}

func (t *serviceSuite) TestServiceIdleShutdown(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		createSession bool
		serviceAlive  bool
	}{
		{false, false},
		{true, true},
	} {
		opt := service.Options{
			ProxyPort:      1337,
			IdleShutdown:   1,
			PermissiveMode: true,
			Spool:          dir,
			CertPath:       certPath,
			KeyPath:        keyPath,
			Config:         confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)

		var sid string
		if tc.createSession {
			msg := messages.NewCreateSession("permissive", 1338, nil, config.OverrideInspectorsConfig{})
			t.ch <- msg
			res := <-msg.Rch
			c.Assert(res.Err, Equals, nil)
			sid = res.ID
		}

		c.Assert(svc.Alive(), Equals, true)
		time.Sleep(2 * time.Second)
		c.Assert(svc.Alive(), Equals, tc.serviceAlive)

		if !tc.createSession {
			continue
		}

		msg := messages.NewEndSession(sid)
		t.ch <- msg
		err = <-msg.Rch
		c.Assert(err, IsNil)

		time.Sleep(2 * time.Second)
		c.Assert(svc.Alive(), Equals, false)
	}
}

func (t *serviceSuite) TestGetServiceStatus(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	opt := service.Options{
		ProxyPort: 1337,
		Spool:     dir,
		CertPath:  certPath,
		KeyPath:   keyPath,
		Config:    confDir,
	}
	svc, err := service.New(&opt)
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)
	s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
	defer s.Discard()

	msg := messages.NewGetServiceStatus()
	t.ch <- msg
	res := <-msg.Rch

	c.Assert(len(res.ActiveSessions), Equals, 1)
	c.Check(res.ActiveSessions[0].SessionID, Not(Equals), "")
	c.Check(res.ActiveSessions[0].Policy, Equals, "permissive")
	c.Check(res.ActiveSessions[0].Timeout, Equals, uint64(6)*3600)

	err = svc.Stop()
	c.Assert(err, IsNil)
}

func (t *serviceSuite) TestRequestInspection(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	opt := service.Options{
		ProxyPort: 1337,
		Spool:     dir,
		CertPath:  certPath,
		KeyPath:   keyPath,
		Config:    confDir,
	}

	for _, tc := range []struct {
		sessionExists bool
		policy        string
		revoked       bool
		errMsg        string
	}{
		{true, "permissive", false, ""},
		{false, "permissive", false, "cannot inspect request: session foo is not active"},
		{true, "strict", false, "request rejected by inspectors"},
		{false, "strict", false, "cannot inspect request: session foo is not active"},
		{true, "permissive", true, "cannot inspect request: session .* is not active"},
	} {
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, tc.policy == "permissive", nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		a := metadata.NewArtifact()
		if tc.sessionExists {
			a.SessionID = s.ID
			req, err := http.NewRequest(http.MethodGet, "http://example.com/", nil)
			c.Assert(err, IsNil)
			a.Request = req.WithContext(s.WithContext(req.Context()))
			if tc.revoked {
				c.Assert(s.Revoke(s.Token), Equals, true)
			}
		} else {
			a.SessionID = "foo"
		}
		msg := messages.NewRequestInspection(a)
		t.ch <- msg
		res := <-msg.Rch

		if tc.errMsg == "" {
			c.Assert(res, Equals, nil)
		} else {
			c.Assert(res, ErrorMatches, tc.errMsg)
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestEvaluateRequestInspection(c *C) {
	for _, tc := range []struct {
		policy        string
		inspections   metadata.InspectionMap
		expectedError error
	}{
		{"permissive", metadata.InspectionMap{}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Unknown}}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}, "bar": &Inspection{Opinion: opinions.Unknown}}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}, "bar": &Inspection{Opinion: opinions.Rejected}}, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}, "bar": &Inspection{Opinion: opinions.Unknown}}, nil},
		{"strict", metadata.InspectionMap{}, ErrRejectedRequest},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Unknown}}, ErrRejectedRequest},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}}, ErrRejectedRequest},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}}, nil},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}, "bar": &Inspection{Opinion: opinions.Unknown}}, nil},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}, "bar": &Inspection{Opinion: opinions.Rejected}}, ErrRejectedRequest},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}, "bar": &Inspection{Opinion: opinions.Unknown}}, ErrRejectedRequest},
	} {
		s := session.New("/my/spool", 0, tc.policy == "permissive", nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		a := metadata.NewArtifact()
		a.SessionID = s.ID
		a.RequestInspection = tc.inspections
		res := service.EvaluateRequestInspection(s, a)
		c.Assert(res, Equals, tc.expectedError)
	}
}

type responseInspectionTest struct {
	sessionExists bool   // Whether the session was created
	hasArtifact   bool   // Whether the artifact has already been downloaded
	policy        string // The inspection policy (strict or permissive)
	errMsg        string // The expected error message, if any
}

var responseInspectionTests = []responseInspectionTest{{
	sessionExists: true,
	hasArtifact:   false,
	policy:        "permissive",
	errMsg:        "",
}, {
	sessionExists: true,
	hasArtifact:   true,
	policy:        "permissive",
	errMsg:        "",
}, {
	sessionExists: false,
	hasArtifact:   false,
	policy:        "permissive",
	errMsg:        "cannot inspect response: session foo is not active",
}, {
	sessionExists: true,
	hasArtifact:   false,
	policy:        "strict",
	errMsg:        "artifact rejected by inspectors",
}, {
	sessionExists: true,
	hasArtifact:   true,
	policy:        "strict",
	errMsg:        "", // artifact has already been downloaded
}, {
	sessionExists: false,
	hasArtifact:   false,
	policy:        "strict",
	errMsg:        "cannot inspect response: session foo is not active",
}}

func (t *serviceSuite) TestResponseInspection(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	for _, tc := range responseInspectionTests {
		dir := c.MkDir()
		certPath, keyPath, err := createCertFiles(dir)
		c.Assert(err, IsNil)

		confDir := c.MkDir()
		_, err = createInspectorConfigFile(confDir)
		c.Assert(err, IsNil)

		spoolDir := dir
		opt := service.Options{
			ProxyPort: 1337,
			Spool:     spoolDir,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}

		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, tc.policy == "permissive", nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		sha, err := digests.NewSha256Digest("5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03")
		c.Assert(err, IsNil)
		a := metadata.NewArtifact()
		a.Metadata.Sha256 = sha
		a.AssetDir = filepath.Join(s.SessionDir, "assets")

		tmpfile := filepath.Join(spoolDir, "tempfile")
		err = os.WriteFile(tmpfile, []byte("content"), 0644)
		c.Assert(err, IsNil)

		a.Tempfile = tmpfile
		if tc.hasArtifact { // this sha has already been downloaded
			s.A[sha] = a
		}
		if tc.sessionExists {
			a.SessionID = s.ID
		} else {
			a.SessionID = "foo"
		}

		msg := messages.NewResponseInspection(a)
		t.ch <- msg
		res := <-msg.Rch

		// check if temporary file properly deleted
		time.Sleep(500 * time.Millisecond) // GitHub CI needs this
		_, err = os.Stat(a.Tempfile)
		c.Assert(err, ErrorMatches, "stat.*no such file or directory", Commentf("test case: %+v", tc))

		if tc.errMsg == "" {
			c.Assert(res, IsNil)
		} else {
			c.Assert(res, ErrorMatches, tc.errMsg, Commentf("test case: %+v", tc))
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func fakeArtifact(sha digests.Sha256Digest, s *session.Session, c *C) *metadata.Artifact {
	a := metadata.NewArtifact()
	a.Metadata.Sha256 = sha
	a.AssetDir = filepath.Join(s.SessionDir, "assets")
	a.CurrentDownload = metadata.Download{URL: "http://d1", Sha256: sha}

	tmpfile, err := os.CreateTemp("", "tempfile-*")
	c.Assert(err, IsNil)
	defer tmpfile.Close()

	_, err = tmpfile.Write([]byte("content"))
	c.Assert(err, IsNil)

	a.Tempfile = tmpfile.Name()
	a.SessionID = s.ID
	return a
}

func (t *serviceSuite) TestResponseInspectionConcurrent(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	spoolDir := dir
	opt := service.Options{
		ProxyPort: 1337,
		Spool:     spoolDir,
		CertPath:  certPath,
		KeyPath:   keyPath,
		Config:    confDir,
	}

	svc, err := service.New(&opt)
	c.Assert(err, IsNil)

	err = svc.Start()
	c.Assert(err, IsNil)
	s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
	defer s.Discard()

	sha, err := digests.NewSha256Digest("5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03")
	c.Assert(err, IsNil)

	// First artifact download
	a1 := fakeArtifact(sha, s, c)

	// Second artifact download
	a2 := fakeArtifact(sha, s, c)

	msg1 := messages.NewResponseInspection(a1)
	t.ch <- msg1

	msg2 := messages.NewResponseInspection(a2)
	t.ch <- msg2

	res1 := <-msg1.Rch
	c.Assert(res1, IsNil)

	res2 := <-msg2.Rch
	c.Assert(res2, IsNil)

	// check if temporary files properly deleted
	time.Sleep(500 * time.Millisecond) // GitHub CI needs this

	_, err = os.Stat(a1.Tempfile)
	c.Assert(err, ErrorMatches, "stat.*no such file or directory")

	_, err = os.Stat(a2.Tempfile)
	c.Assert(err, ErrorMatches, "stat.*no such file or directory")

	// Check session data
	c.Assert(s.A, HasLen, 1) // Artifact is added once
	a := s.A[sha]
	c.Assert(a.Downloads, HasLen, 2)

	err = svc.Stop()
	c.Assert(err, IsNil)
}

func (t *serviceSuite) TestEvaluateResponseInspection(c *C) {
	for _, tc := range []struct {
		policy        string
		inspections   metadata.InspectionMap
		result        opinions.OpinionKind
		expectedError error
	}{
		{"permissive", metadata.InspectionMap{}, opinions.Rejected, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Unknown}}, opinions.Rejected, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}}, opinions.Rejected, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}}, opinions.Approved, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}, "bar": &Inspection{Opinion: opinions.Unknown}}, opinions.Approved, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}, "bar": &Inspection{Opinion: opinions.Rejected}}, opinions.Rejected, nil},
		{"permissive", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}, "bar": &Inspection{Opinion: opinions.Unknown}}, opinions.Rejected, nil},
		{"strict", metadata.InspectionMap{}, opinions.Rejected, ErrRejectedArtifact},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Unknown}}, opinions.Rejected, ErrRejectedArtifact},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}}, opinions.Rejected, ErrRejectedArtifact},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}}, opinions.Approved, nil},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}, "bar": &Inspection{Opinion: opinions.Unknown}}, opinions.Approved, nil},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Approved}, "bar": &Inspection{Opinion: opinions.Rejected}}, opinions.Rejected, ErrRejectedArtifact},
		{"strict", metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Rejected}, "bar": &Inspection{Opinion: opinions.Unknown}}, opinions.Rejected, ErrRejectedArtifact},
	} {
		s := session.New("/my/spool", 0, tc.policy == "permissive", nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		a := metadata.NewArtifact()
		a.SessionID = s.ID
		a.RequestInspection = metadata.InspectionMap{"foo": &Inspection{Opinion: opinions.Pending}}
		a.ResponseInspection = tc.inspections
		res := service.EvaluateResponseInspection(s, a)
		c.Assert(res, Equals, tc.expectedError)
	}
}
func (t *serviceSuite) TestCreateSession(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		permissiveMode  bool
		passthroughMode bool
		policy          string
		passthrough     bool
		sec             []secrets.Secret
		errMsg          string
	}{
		{true, false, "permissive", false, nil, ""},
		{false, false, "permissive", false, nil, "Invalid session policy"},
		{false, false, "strict", false, nil, ""},
		{false, true, "strict", true, nil, ""},
		{false, false, "strict", true, nil, "Passthrough mode is not allowed"},
		{true, true, "permissive", true, nil, ""},
		{false, true, "permissive", true, nil, "Invalid session policy"},
		{true, false, "permissive", true, nil, "Passthrough mode is not allowed"},
		{true, true, "passthrough", false, nil, "Invalid session policy"},
		// Cases for secrets
		// Good secret declaration
		{true, false, "permissive", false, []secrets.Secret{{Type: secrets.BasicAuthType, URL: glob.MustCompile("www.example.com"), BasicCreds: "user:passwd"}}, ""},
		// Missing type
		{true, false, "permissive", false, []secrets.Secret{{}}, secrets.ErrMissingSecretType.Error()},
		// Missing url
		{true, false, "permissive", false, []secrets.Secret{{Type: secrets.BasicAuthType}}, secrets.ErrMissingSecretURL.Error()},
		// Invalid type
		{true, false, "permissive", false, []secrets.Secret{{Type: "invalid-type"}}, secrets.ErrInvalidSecretType.Error()},
		// Missing basic creds
		{true, false, "permissive", false, []secrets.Secret{{Type: secrets.BasicAuthType, URL: glob.MustCompile("www.example.com")}}, secrets.ErrMissingBasicCreds.Error()},
		// Missing macaroon
		{true, false, "permissive", false, []secrets.Secret{{Type: secrets.MacaroonType, URL: glob.MustCompile("www.example.com")}}, secrets.ErrMissingMacaroonCreds.Error()},
	} {
		opt := service.Options{
			ProxyPort:       1337,
			Spool:           dir,
			PermissiveMode:  tc.permissiveMode,
			PassthroughMode: tc.passthroughMode,
			CertPath:        certPath,
			KeyPath:         keyPath,
			Config:          confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)

		msg := messages.NewCreateSession(tc.policy, 666, tc.sec, config.OverrideInspectorsConfig{})
		msg.Passthrough = tc.passthrough
		t.ch <- msg
		res := <-msg.Rch

		if tc.errMsg == "" {
			c.Assert(res.Err, Equals, nil)
			s := session.GetSession(res.ID)
			c.Assert(s.Permissive, Equals, tc.policy == "permissive")
			c.Assert(s.Passthrough, Equals, tc.passthrough)
			c.Assert(s.Metadata().Policy, Equals, tc.policy)
			c.Assert(s.Metadata().Passthrough, Equals, tc.passthrough)
			s.Discard()
		} else {
			c.Assert(res.Err, ErrorMatches, tc.errMsg)
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestDeleteResources(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	for _, tc := range []struct {
		sessionExists bool
		errMsg        string
	}{
		{false, ""},
		{true, "session not finished"},
	} {
		dir := c.MkDir()
		certPath, keyPath, err := createCertFiles(dir)
		c.Assert(err, IsNil)

		spoolDir := dir

		confDir := c.MkDir()
		_, err = createInspectorConfigFile(confDir)
		c.Assert(err, IsNil)

		opt := service.Options{
			ProxyPort: 1337,
			Spool:     spoolDir,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}

		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)

		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		var sid string
		if tc.sessionExists {
			sid = s.ID
		} else {
			sid = "other value"
		}

		msg := messages.NewDeleteResources(sid)
		t.ch <- msg
		res := <-msg.Rch

		if tc.errMsg == "" {
			c.Assert(res, Equals, nil)
		} else {
			c.Assert(res, ErrorMatches, tc.errMsg)
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestRevokeToken(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		sessionExists bool
		tokenIsValid  bool
		err           error
	}{
		{true, true, nil},
		{true, false, messages.ErrInvalidSessionToken},
		{false, true, messages.ErrSessionNotFound},
	} {
		opt := service.Options{
			ProxyPort: 1337,
			Spool:     dir,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		var sid string
		if tc.sessionExists {
			sid = s.ID
		} else {
			sid = "other value"
		}

		var token string
		if tc.tokenIsValid {
			token = s.Token
		} else {
			token = "invalid-token"
		}

		msg := messages.NewRevokeToken(sid, token)
		t.ch <- msg
		res := <-msg.Rch

		if tc.err == nil {
			c.Assert(res.Err, IsNil)
			c.Assert(res.SpoolPath, Equals, dir)
			c.Assert(res.SessionID, Equals, s.ID)
		} else {
			c.Assert(res.Err, Equals, tc.err)
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestGetSessionReport(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	for _, tc := range []struct {
		sessionExists bool
		tokenRevoked  bool
		err           error
	}{
		{true, true, nil},
		{true, false, messages.ErrSessionActive},
		{false, true, messages.ErrSessionNotFound},
	} {
		dir := c.MkDir()
		certPath, keyPath, err := createCertFiles(dir)
		c.Assert(err, IsNil)

		confDir := c.MkDir()
		_, err = createInspectorConfigFile(confDir)
		c.Assert(err, IsNil)

		opt := service.Options{
			ProxyPort: 1337,
			Spool:     dir,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		var sid string
		if tc.sessionExists {
			sid = s.ID
		} else {
			sid = "other value"
		}

		if tc.tokenRevoked {
			s.Revoke(s.Token)
		}

		msg := messages.NewSessionReport(sid)
		t.ch <- msg
		res := <-msg.Rch

		if tc.err == nil {
			c.Assert(res.Err, IsNil)
			c.Assert(res.Artifacts, DeepEquals, []*metadata.Artifact{})
			c.Assert(res.SessionID, Equals, s.ID)
			c.Assert(res.SpoolPath, Equals, filepath.Join(dir, s.ID))
		} else {
			c.Assert(res.Err, Equals, tc.err)
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestEndSession(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		sessionExists bool
		tokenRevoked  bool
		err           error
	}{
		{true, true, nil},
		{true, false, nil},
		{false, true, messages.ErrSessionNotFound},
	} {
		opt := service.Options{
			ProxyPort: 1337,
			Spool:     dir,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		var sid string
		if tc.sessionExists {
			sid = s.ID
		} else {
			sid = "other value"
		}

		if tc.tokenRevoked {
			s.Revoke(s.Token)
		}

		msg := messages.NewEndSession(sid)
		t.ch <- msg
		err = <-msg.Rch

		c.Assert(err, Equals, tc.err)

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestControlAuthentication(c *C) {
	restorer := service.MockNewControlServer(func(port int, ch chan interface{}, creds string) *control.Server {
		t.controlPort = port
		t.controlAuth = creds
		return &control.Server{}
	})
	defer restorer()

	restorer = service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	os.Setenv("FETCH_SERVICE_AUTH", "suzy:shalamacookie")
	_, err := service.New(serviceOptionsFixture(c))
	c.Assert(err, IsNil)
	c.Assert(t.controlAuth, Equals, "suzy:shalamacookie")
}

func (t *serviceSuite) TestFetchctlConfiguration(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		operation string
		optype    string
		dryRun    bool
		cfgFail   bool
		result    string
		message   string
	}{
		{"version", "", false, false, "ok", version.Version},
		{"update-config", "foo", false, false, "ok", "configuration updated"},
		{"update-config", "foo", false, true, "error", "foo configuration update error"},
		{"update-config", "foo", true, false, "ok", "configuration validated"},
		{"", "", false, false, "error", "unsupported operation"},
		{"invalid", "", false, false, "error", "unsupported operation"},
	} {
		restorer = service.MockConfigUpdateConfig(func(optype string, dryRun bool, payload []byte, cfgdir string) error {
			if tc.cfgFail {
				return errors.New("something failed")
			}
			return nil
		})
		defer restorer()

		spool := filepath.Join(dir, "spool")
		opt := service.Options{
			ProxyPort: 1337,
			Spool:     spool,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		msg := messages.NewFetchCtl(tc.operation, tc.optype, tc.dryRun, nil)
		t.ch <- msg
		res := <-msg.Rch

		c.Assert(res.Status, Equals, tc.result)
		c.Assert(res.Message, Equals, tc.message)

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestFetchctlCertificateUpdate(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		dryRun  bool
		fail    bool
		result  string
		message string
	}{
		{false, false, "ok", "proxy certificate updated"},
		{false, true, "error", "certificate update error"},
		{true, false, "ok", "certificate validated"},
	} {
		restorer = service.MockProxyUpdateCert(func(validateOnly bool, payload []byte, certPath, keyPath string) error {
			if tc.fail {
				return errors.New("something failed")
			}
			return nil
		})
		defer restorer()

		spool := filepath.Join(dir, "spool")
		opt := service.Options{
			ProxyPort: 1337,
			Spool:     spool,
			CertPath:  certPath,
			KeyPath:   keyPath,
			Config:    confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)
		s := session.New(opt.Spool, 0, true, nil, config.OverrideInspectorsConfig{})
		defer s.Discard()

		msg := messages.NewFetchCtl("update-cert", "", tc.dryRun, nil)
		t.ch <- msg
		res := <-msg.Rch

		c.Assert(res.Status, Equals, tc.result)
		c.Assert(res.Message, Equals, tc.message)

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

func (t *serviceSuite) TestFetchctlCreateSession(c *C) {
	restorer := service.MockNewHTTPProxy(func(port int, spool string, cert, key []byte, ch chan interface{}) (*proxy.HTTPProxy, error) {
		t.ch = ch
		t.proxyPort = port
		return &proxy.HTTPProxy{}, nil
	})
	defer restorer()

	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		allowPermissive  bool
		allowPassthrough bool
		mode             string
		passthrough      bool
		timeout          int
		wantMode         string // empty if the request must be rejected
		wantError        string
	}{
		{true, false, "strict", false, 0, "strict", ""},
		{false, false, "strict", false, 60, "strict", ""},
		{true, false, "permissive", false, 0, "permissive", ""},
		{false, false, "permissive", false, 0, "strict", ""},
		{false, true, "strict", true, 0, "strict, passthrough", ""},
		{true, true, "permissive", true, 0, "permissive, passthrough", ""},
		{false, true, "permissive", true, 0, "strict, passthrough", ""},
		{true, false, "permissive", true, 0, "", "Passthrough mode is not allowed"},
		{true, true, "passthrough", false, 0, "", "Invalid session policy"},
		{false, true, "", true, 0, "strict, passthrough", ""},
	} {
		var ss *session.Session
		restorer = service.MockSessionNewWithID(func(sessionID, token, spool string, timeout time.Duration, permissive, passthrough bool, sec []secrets.Secret, inspectorsConfig config.OverrideInspectorsConfig) *session.Session {
			c.Check(sessionID, Equals, "x")
			c.Check(token, Equals, "y")
			c.Check(timeout, Equals, time.Duration(tc.timeout)*time.Second)
			c.Check(passthrough, Equals, tc.passthrough)

			ss = session.NewWithIDAndPassthrough(sessionID, token, spool, timeout, permissive, passthrough, sec, inspectorsConfig)
			return ss
		})
		defer restorer()

		spool := filepath.Join(dir, "spool")
		opt := service.Options{
			ProxyPort:       1337,
			Spool:           spool,
			CertPath:        certPath,
			KeyPath:         keyPath,
			PermissiveMode:  tc.allowPermissive,
			PassthroughMode: tc.allowPassthrough,
			Config:          confDir,
		}
		svc, err := service.New(&opt)
		c.Assert(err, IsNil)

		err = svc.Start()
		c.Assert(err, IsNil)

		payload := fmt.Sprintf(`{"session-id":"x","token":"y","timeout":%d,"mode":%q,"passthrough":%t}`, tc.timeout, tc.mode, tc.passthrough)
		msg := messages.NewFetchCtl("create-session", "", false, []byte(payload))
		t.ch <- msg
		res := <-msg.Rch
		if tc.wantError != "" {
			c.Check(ss, IsNil)
			c.Check(res.Status, Equals, "error")
			c.Check(res.Message, Equals, tc.wantError)
		} else {
			c.Assert(res.Status, Equals, "ok")
			c.Check(res.Message, Equals, fmt.Sprintf("session x:y created (%s)", tc.wantMode))
			ss.Discard()
		}

		err = svc.Stop()
		c.Assert(err, IsNil)
	}
}

type loadConfigsOrDefaultTest struct {
	isSnap       bool   // Whether we're running from snap
	hasConfig    bool   // Whether the user has created a configuration file
	finalConfDir string // The directory configuration will be loaded from
}

var loadConfigsOrDefaultTests = []loadConfigsOrDefaultTest{{
	isSnap:       false,
	hasConfig:    false,
	finalConfDir: "/user/config",
}, {
	isSnap:       false,
	hasConfig:    true,
	finalConfDir: "/user/config",
}, {
	isSnap:       true,
	hasConfig:    false,
	finalConfDir: "/snap/fetch-service/x1/conf",
}, {
	isSnap:       true,
	hasConfig:    true,
	finalConfDir: "/user/config",
}}

func (t *serviceSuite) TestLoadHTTPProxyRulesOrDefault(c *C) {
	var aclConfigDir string

	for _, tc := range loadConfigsOrDefaultTests {
		restorer := service.MockConfigLoadProxyHTTPRules(func(cfgdir string) error {
			aclConfigDir = cfgdir
			if tc.hasConfig && cfgdir == "/user/config" {
				return nil
			}
			if tc.isSnap && cfgdir == "/snap/fetch-service/x1/conf" {
				return nil
			}
			return os.ErrNotExist
		})
		defer restorer()

		if tc.isSnap {
			os.Setenv("SNAP", "/snap/fetch-service/x1")
			defer os.Unsetenv("SNAP")

			os.Setenv("SNAP_NAME", "fetch-service")
			defer os.Unsetenv("SNAP_NAME")
		}

		aclConfigDir = ""
		err := service.LoadHTTPProxyRulesOrDefault("/user/config")
		c.Assert(err, IsNil)
		c.Assert(aclConfigDir, Equals, tc.finalConfDir, Commentf("test case: %+v", tc))
	}
}

type loadInspectorsConfigsOrDefaultTest struct {
	isSnap        bool // Whether we're running from snap
	hasConfig     bool // Whether the user has created a configuration file
	hasSnapConfig bool // Whether the a configuration file was found in the snap
	overrideFail  bool // Whether the configurations overriding failed or not
	err           error
}

var errOverride = errors.New("unable to override conf")

var loadInspectorsConfigsOrDefaultTests = []loadInspectorsConfigsOrDefaultTest{{
	isSnap:        false,
	hasSnapConfig: false,
	hasConfig:     false,
	err:           os.ErrNotExist,
}, {
	isSnap:        false,
	hasSnapConfig: false,
	hasConfig:     true,
}, {
	isSnap:        true,
	hasSnapConfig: false,
	hasConfig:     false,
	err:           os.ErrNotExist,
}, {
	isSnap:        true,
	hasSnapConfig: true,
	hasConfig:     false,
}, {
	isSnap:        true,
	hasSnapConfig: true,
	hasConfig:     false,
}, {
	isSnap:        true,
	hasSnapConfig: true,
	hasConfig:     false,
	overrideFail:  true,
	err:           errOverride,
}}

func (t *serviceSuite) TestInspectorsConfigOrDefault(c *C) {
	for _, tc := range loadInspectorsConfigsOrDefaultTests {
		restorerConfigLoadInspectorsConfig := service.MockConfigLoadInspectorsConfig(func(cfgdir string) error {
			if tc.hasConfig && cfgdir == "/user/config" {
				return nil
			}
			if tc.isSnap && tc.hasSnapConfig && cfgdir == "/snap/fetch-service/x1/conf" {
				return nil
			}
			return os.ErrNotExist
		})
		defer restorerConfigLoadInspectorsConfig()

		restorerConfigLoadOverrideInspectorsConfig := service.MockConfigLoadOverrideInspectorsConfig(func(cfgdir string) error {
			if tc.hasConfig && cfgdir == "/user/config" {
				return nil
			}
			if tc.overrideFail {
				return errOverride
			}
			return os.ErrNotExist
		})
		defer restorerConfigLoadOverrideInspectorsConfig()

		if tc.isSnap {
			os.Setenv("SNAP", "/snap/fetch-service/x1")
			os.Setenv("SNAP_NAME", "fetch-service")
		}

		err := service.LoadDefaultInspectorsConfigCombine("/user/config")
		c.Assert(err, Equals, tc.err)

		os.Unsetenv("SNAP")
		os.Unsetenv("SNAP_NAME")
	}
}

func createCertFiles(dir string) (string, string, error) {
	certPath := filepath.Join(dir, "cert")
	if err := os.WriteFile(certPath, testutils.ProxyCert, 0644); err != nil {
		return "", "", err
	}

	keyPath := filepath.Join(dir, "key")
	if err := os.WriteFile(keyPath, testutils.ProxyKey, 0644); err != nil {
		return "", "", err
	}

	return certPath, keyPath, nil
}

func createInspectorConfigFile(dir string) (string, error) {
	confPath := filepath.Join(dir, inspectorsConfigFile)
	if err := os.WriteFile(confPath, testutils.DefaultInspectorsConf, 0644); err != nil {
		return "", err
	}

	return confPath, nil
}

func serviceOptionsFixture(c *C) *service.Options {
	dir := c.MkDir()
	certPath, keyPath, err := createCertFiles(dir)
	c.Assert(err, IsNil)

	confDir := c.MkDir()
	_, err = createInspectorConfigFile(confDir)
	c.Assert(err, IsNil)

	return &service.Options{
		ProxyPort:   1337,
		ControlPort: 7331,
		CertPath:    certPath,
		KeyPath:     keyPath,
		Config:      confDir,
	}
}
