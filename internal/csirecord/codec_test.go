package csirecord

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

const goldenBody = `{"Format":1,"Cluster":"01000000-0000-0000-0000-000000000001","Store":"01000000-0000-0000-0000-000000000002","Worker":"r0","LastStage":3,"LastPublication":8,"Stages":[{"Volume":"01000000-0000-0000-0000-00000000000a","View":"music-writer","Boot":"01000000-0000-0000-0000-000000000014","Generation":3,"State":"staged","End":"","Authority":{"Incarnation":"01000000-0000-0000-0000-000000000066","Epoch":1,"Closure":"abababababababababababababababababababababababababababababababab"},"Publications":[{"Generation":8,"Pod":"p1","Target":"/pods/p1/mount","Mode":"SINGLE_NODE_WRITER"}]}]}`

const goldenClaim = `{"Format":1,"Cluster":"01000000-0000-0000-0000-000000000001","Volume":"01000000-0000-0000-0000-00000000000a","Highest":3,"Worker":"r0","Store":"01000000-0000-0000-0000-000000000002","Stage":3,"View":"music-writer","Boot":"01000000-0000-0000-0000-000000000014","Unproven":[{"Stage":1,"View":"music-writer","Boot":"01000000-0000-0000-0000-000000000015"}]}`

const goldenFree = `{"Format":1,"Cluster":"01000000-0000-0000-0000-000000000001","Volume":"01000000-0000-0000-0000-00000000000a","Highest":0,"Worker":"","Store":"00000000-0000-0000-0000-000000000000","Stage":0,"View":"","Boot":"00000000-0000-0000-0000-000000000000","Unproven":[]}`

func framed(body string) []byte {
	sum := sha256.Sum256([]byte(body))
	return []byte("homelabfs.csi-records/1 " + hex.EncodeToString(sum[:]) + "\n" + body)
}

func goldenDocument() document {
	return document{Format: 1, Cluster: testCluster, Store: tid(2), Worker: "r0", LastStage: 3, LastPublication: 8, Stages: []Stage{{
		Volume: volA, View: "music-writer", Boot: boot1, Generation: 3, State: Staged, Authority: auth(102, 1),
		Publications: []Publication{{Generation: 8, Pod: "p1", Target: "/pods/p1/mount", Mode: SingleNodeWriter}},
	}}}
}

func TestGoldenBytes(t *testing.T) {
	data, err := encodeDocument(goldenDocument())
	if err != nil || string(data) != string(framed(goldenBody)) {
		t.Fatalf("record file changed: %v\n%s", err, data)
	}
	if _, err := decodeDocument(data); err != nil {
		t.Fatal(err)
	}
	for _, golden := range []string{goldenClaim, goldenFree} {
		c, err := decodeClaim([]byte(golden), testCluster, volA)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := encodeClaim(c); err != nil || string(again) != golden {
			t.Fatalf("claim changed: %v\n%s", err, again)
		}
	}
}

// Each body has a correct checksum, so only the strict decoder can refuse it.
func TestStrictRecordDecoding(t *testing.T) {
	second := `{"Generation":9,"Pod":"p2","Target":"/pods/p1/mount","Mode":"SINGLE_NODE_WRITER"}`
	for name, r := range map[string][2]string{
		"unknown field":         {`"Format":1,`, `"Format":1,"Extra":0,`},
		"duplicate field":       {`"Format":1,`, `"Format":1,"Format":1,`},
		"case variant":          {`"Worker"`, `"worker"`},
		"missing field":         {`"LastStage":3,`, ``},
		"space":                 {`"Format":1,`, `"Format": 1,`},
		"format":                {`"Format":1,`, `"Format":2,`},
		"null publications":     {goldenBody[strings.Index(goldenBody, `[{"Generation"`):], `null}]}`},
		"uppercase UUID":        {`00000000000a`, `00000000000A`},
		"zero store":            {`"Store":"01000000-0000-0000-0000-000000000002"`, `"Store":"00000000-0000-0000-0000-000000000000"`},
		"counter below stage":   {`"LastStage":3`, `"LastStage":2`},
		"counter below publish": {`"LastPublication":8`, `"LastPublication":7`},
		"negative counter":      {`"LastStage":3`, `"LastStage":-3`},
		"unknown state":         {`"staged"`, `"ready"`},
		"end of a live stage":   {`"End":""`, `"End":"unmounted"`},
		"closing without end":   {`"staged"`, `"closing"`},
		"read-only mode":        {`SINGLE_NODE_WRITER`, `MULTI_NODE_READER_ONLY`},
		"zero epoch":            {`"Epoch":1`, `"Epoch":0`},
		"shared target":         {`_WRITER"}`, `_WRITER"},` + second},
		"trailing value":        {`}]}]}`, `}]}]}{}`},
	} {
		body := strings.Replace(goldenBody, r[0], r[1], 1)
		if body == goldenBody {
			t.Fatalf("%s: case changes nothing", name)
		}
		_, err := decodeDocument(framed(body))
		want(t, err, ErrCorrupt, name)
	}
}

func TestStrictClaimDecoding(t *testing.T) {
	for name, r := range map[string][2]string{
		"unknown field":           {`"Format":1,`, `"Format":1,"Extra":0,`},
		"format":                  {`"Format":1,`, `"Format":2,`},
		"other volume":            {`00000000000a`, `00000000000b`},
		"other cluster":           {`000000000001"`, `000000000009"`},
		"stage above highest":     {`"Highest":3`, `"Highest":2`},
		"stage without view":      {`"View":"music-writer","Boot":"01000000-0000-0000-0000-000000000014"`, `"View":"","Boot":"01000000-0000-0000-0000-000000000014"`},
		"holder without store":    {`"Store":"01000000-0000-0000-0000-000000000002"`, `"Store":"00000000-0000-0000-0000-000000000000"`},
		"free with stage":         {`"Worker":"r0"`, `"Worker":""`},
		"unproven is the current": {`[{"Stage":1`, `[{"Stage":3`},
		"null unproven":           {goldenClaim[strings.Index(goldenClaim, `[{"Stage"`):], `null}`},
		"trailing space":          {`}]}`, `}]} `},
	} {
		data := strings.Replace(goldenClaim, r[0], r[1], 1)
		if data == goldenClaim {
			t.Fatalf("%s: case changes nothing", name)
		}
		_, err := decodeClaim([]byte(data), testCluster, volA)
		want(t, err, ErrCorrupt, name)
	}
	holderOfNothing := strings.NewReplacer(`"Worker":""`, `"Worker":"r0"`, `"Store":"00`, `"Store":"01`).Replace(goldenFree)
	_, err := decodeClaim([]byte(holderOfNothing), testCluster, volA)
	want(t, err, ErrCorrupt, "holder of nothing")
}

func FuzzDecodeRecords(f *testing.F) {
	f.Add(framed(goldenBody))
	f.Add([]byte(goldenClaim))
	f.Fuzz(func(t *testing.T, data []byte) {
		if d, err := decodeDocument(data); err == nil {
			if again, err := encodeDocument(d); err != nil || string(again) != string(data) {
				t.Fatalf("accepted noncanonical records: %v", err)
			}
		}
		if c, err := decodeClaim(data, testCluster, volA); err == nil {
			if again, err := encodeClaim(c); err != nil || string(again) != string(data) {
				t.Fatalf("accepted noncanonical claim: %v", err)
			}
		}
	})
}
