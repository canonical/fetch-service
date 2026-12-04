// -*- Mode: Go; indent-tabs-mode: t -*-

/*
 * Copyright 2026 Canonical Ltd.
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

package deb

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	arGlobalHeader     = "!<arch>\n"
	arHeaderSize       = 60
	arHeaderEndMagic   = "`\n"
)

type arHeader struct {
	Name string
	Size int64
}

type arReader struct {
	r       io.Reader
	started bool
	nb      int64
	pad     int64
}

func newArReader(r io.Reader) *arReader {
	return &arReader{r: r}
}

func (rd *arReader) skipUnread() error {
	skip := rd.nb + rd.pad
	rd.nb, rd.pad = 0, 0
	if skip == 0 {
		return nil
	}
	if seeker, ok := rd.r.(io.Seeker); ok {
		_, err := seeker.Seek(skip, io.SeekCurrent)
		return err
	}
	_, err := io.CopyN(io.Discard, rd.r, skip)
	return err
}

func (rd *arReader) next() (*arHeader, error) {
	if !rd.started {
		rd.started = true
		var magic [len(arGlobalHeader)]byte
		if _, err := io.ReadFull(rd.r, magic[:]); err != nil {
			return nil, err
		}
		if !bytes.Equal(magic[:], []byte(arGlobalHeader)) {
			return nil, errors.New("invalid global ar header")
		}
	}

	if err := rd.skipUnread(); err != nil {
		return nil, err
	}

	var buf [arHeaderSize]byte
	if _, err := io.ReadFull(rd.r, buf[:]); err != nil {
		return nil, err
	}

	if string(buf[58:60]) != arHeaderEndMagic {
		return nil, errors.New("invalid ar member header")
	}

	sizeField := strings.TrimRight(string(buf[48:58]), " ")
	size, err := strconv.ParseInt(sizeField, 10, 64)
	if err != nil || size < 0 {
		return nil, fmt.Errorf("invalid ar member size %q", sizeField)
	}

	name := strings.TrimRight(string(buf[0:16]), " ")
	rd.nb = size
	rd.pad = size % 2

	return &arHeader{
		Name: name,
		Size: size,
	}, nil
}

func (rd *arReader) Read(b []byte) (int, error) {
	if rd.nb <= 0 {
		return 0, io.EOF
	}
	if int64(len(b)) > rd.nb {
		b = b[:rd.nb]
	}
	n, err := rd.r.Read(b)
	rd.nb -= int64(n)
	return n, err
}
