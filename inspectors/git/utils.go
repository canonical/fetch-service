// -*- Mode: Go; indent-tabs-mode: t -*-

/*
 * Copyright 2024-2025 Canonical Ltd.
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
 */

package git

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/canonical/fetch-service/logger"
)

type GitPackfileSideband int8

const (
	PackfileData GitPackfileSideband = iota + 1
	PackfileProgress
	PackfileErrors
)

// UnpackObjects creates a work tree in dir from a file containing
// packed objects.
func UnpackObjects(f io.ReadSeeker, dir string, sl logger.Logger) error {
	sl.Info("unpacking git objects")

	cmd := execCommand(sl, "git", "init-db", "-q")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		sl.Errorf("git init-db failed: %s", out)
		return fmt.Errorf("git init-db: %w: %s", err, strings.TrimRight(string(out), "\n"))
	}

	// FIXME: parse protocol for want-refs
	pos, _ := f.Seek(0, io.SeekCurrent)
	if _, err := decodeGitProtocol(f, sl); err != nil {
		sl.Errorf("git protocol decode failed at offset %d: %s", pos, err)
		return fmt.Errorf("decode git protocol at offset %d: %w", pos, err)
	}

	path := "/usr/lib/git-core/git-unpack-objects"
	if _, err := os.Stat(path); err != nil {
		path = "/snap/fetch-service/current/usr/lib/git-core/git-unpack-objects"
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("cannot find git-unpack-objects: %w", err)
		}
	}

	cmd = execCommand(sl, path, "-q")
	cmd.Dir = dir
	var unpackOutput bytes.Buffer
	cmd.Stderr = &unpackOutput
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git-unpack-objects execution error: %s", err)
	}

	err = readPack(f, pipe, sl)
	if err != nil {
		if err := pipe.Close(); err != nil {
			return err
		}
		if err := cmd.Wait(); err != nil {
			sl.Errorf("error waiting for git-unpack-objects: %s", err)
		}
		return fmt.Errorf("error reading git pack: %w", err)
	}

	// this shouldn't be necessary but strange things happen if you're
	// running on a RAM-backed filesystem
	time.Sleep(200 * time.Millisecond)

	pipe.Close()

	if err := cmd.Wait(); err != nil {
		sl.Errorf("git-unpack-objects failed: %s", unpackOutput.String())
		return fmt.Errorf("git-unpack-objects: %w: %s", err, strings.TrimRight(unpackOutput.String(), "\n"))
	}

	return nil
}

func Checkout(dir, ref string, sl logger.Logger) error {
	sl.Debugf("checkout git ref %s", ref)

	cmd := execCommand(sl, "git", "checkout", "-q", ref)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		sl.Errorf("git checkout failed: %s", out.String())
		return fmt.Errorf("git checkout: %w: %s", err, strings.TrimRight(out.String(), "\n"))
	}
	return nil
}

func readPack(f io.Reader, w io.Writer, sl logger.Logger) error {
	sl.Debug("read git pack")
	buf := make([]byte, 4)
	var err error

	for {
		_, err = f.Read(buf)
		if err != nil {
			return err
		}

		// From the git protocol documentation:
		// "Each packet starting with the packet-line length of the amount of
		// data that follows, followed by a single byte specifying the sideband
		// the following data is coming in on."

		var size int64
		size, err = strconv.ParseInt(string(buf), 16, 32)
		if err != nil {
			return err
		}

		// 0005x means 5 bytes total, 4 bytes containing the size (5) and one
		// byte is the sideband.

		if size < 5 {
			sl.Debugf("pack size %04x", size)
			break
		}

		gitSidebandByte := make([]byte, 1)

		if _, err := f.Read(gitSidebandByte); err != nil {
			return err
		}

		databuf := make([]byte, size-5)
		if _, err = f.Read(databuf); err != nil {
			return err
		}

		// From the git protocol documentation:
		// "The sideband byte will be a 1, 2 or a 3. Sideband 1 will contain packfile
		// data, sideband 2 will be used for progress information that the client will
		// generally print to stderr and sideband 3 is used for error information."

		if GitPackfileSideband(gitSidebandByte[0]) != PackfileData {
			sl.Debugf("Non-package data, skipping...")
			continue
		}

		// Only sideband 1 is processed by the git inspector.

		if _, err = w.Write(databuf); err != nil {
			return err
		}
	}

	return nil
}

func execCommand(sl logger.Logger, name string, args ...string) *exec.Cmd {
	sl.Debugf("command to execute: %s %v", name, args)
	cmd := exec.Command(name, args...)
	// The service runs inside a snap. System and user git configuration
	// files may be inaccessible there (e.g. reading /etc/gitconfig can be
	// denied by the confinement, which makes git exit with "unknown error
	// occurred while reading the configuration files"). The inspection
	// commands don't need any of that configuration, so skip it entirely.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd
}
