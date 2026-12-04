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
	"io"
	"testing"
)

func TestArReaderRejectsNegativeSize(t *testing.T) {
	// Valid global header + 60-byte member header with negative size "-1        ".
	archive := bytes.NewBufferString("!<arch>\n")
	header := make([]byte, arHeaderSize)
	copy(header[0:16], "debian-binary   ")
	copy(header[16:48], "0           0     0     100644  ")
	copy(header[48:58], "-1        ")
	copy(header[58:60], arHeaderEndMagic)
	archive.Write(header)

	rd := newArReader(archive)
	_, err := rd.next()
	if err == nil || err.Error() != `invalid ar member size "-1"` {
		t.Fatalf("expected invalid ar member size error, got %v", err)
	}
}

func TestArReaderRejectsBadHeaderMagic(t *testing.T) {
	archive := bytes.NewBufferString("!<arch>\n")
	header := make([]byte, arHeaderSize)
	copy(header[0:16], "debian-binary   ")
	copy(header[48:58], "4         ")
	copy(header[58:60], "XX")
	archive.Write(header)

	rd := newArReader(archive)
	_, err := rd.next()
	if err == nil || err.Error() != "invalid ar member header" {
		t.Fatalf("expected invalid ar member header error, got %v", err)
	}
}

func TestArReaderReadEmptyReturnsEOF(t *testing.T) {
	rd := newArReader(bytes.NewBuffer(nil))
	buf := make([]byte, 8)
	n, err := rd.Read(buf)
	if n != 0 || err != io.EOF {
		t.Fatalf("expected (0, io.EOF), got (%d, %v)", n, err)
	}
}
