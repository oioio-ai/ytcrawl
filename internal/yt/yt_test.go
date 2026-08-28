package yt

import "testing"

func TestClassifyURL(t *testing.T) {
	cases := []struct {
		in   string
		want Kind
	}{
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ", KindVideo},
		{"https://youtube.com/watch?v=abc12345678&t=30s", KindVideo},
		{"https://youtu.be/dQw4w9WgXcQ", KindVideo},
		{"https://www.youtube.com/shorts/abcdefghijk", KindVideo},
		{"https://www.youtube.com/live/abcdefghijk", KindVideo},
		{"https://youtube.com/@somechannel", KindChannel},
		{"https://www.youtube.com/channel/UCxyz123", KindChannel},
		{"https://www.youtube.com/c/somename", KindChannel},
		{"https://www.youtube.com/user/somename", KindChannel},
		{"https://www.youtube.com/playlist?list=PLxyz", KindChannel},
		{"https://vimeo.com/12345", KindUnknown},
		{"https://youtube.com/", KindUnknown},
		{"", KindUnknown},
		{"not a url", KindUnknown},
	}
	for _, tc := range cases {
		got, _ := ClassifyURL(tc.in)
		if got != tc.want {
			t.Errorf("ClassifyURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}