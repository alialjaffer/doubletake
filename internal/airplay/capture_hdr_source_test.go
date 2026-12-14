package airplay

import "testing"

func TestHDRFromProbeOutput(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "10-bit PQ",
			out:  "pix_fmt=yuv420p10le\ncolor_transfer=smpte2084\ncolor_primaries=bt2020\n",
			want: true,
		},
		{
			name: "10-bit HLG",
			out:  "pix_fmt=yuv420p10le\ncolor_transfer=arib-std-b67\ncolor_primaries=bt2020\n",
			want: true,
		},
		{
			name: "8-bit SDR",
			out:  "pix_fmt=yuv420p\ncolor_transfer=unknown\ncolor_primaries=unknown\n",
			want: false,
		},
		{
			name: "8-bit tagged PQ is not a real HDR source",
			out:  "pix_fmt=yuv420p\ncolor_transfer=smpte2084\ncolor_primaries=bt2020\n",
			want: false,
		},
		{
			name: "10-bit SDR stays SDR",
			out:  "pix_fmt=yuv420p10le\ncolor_transfer=bt709\ncolor_primaries=bt709\n",
			want: false,
		},
		{
			name: "empty output",
			out:  "",
			want: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := hdrFromProbeOutput(test.out); got != test.want {
				t.Fatalf("hdrFromProbeOutput(%q) = %v, want %v", test.out, got, test.want)
			}
		})
	}
}
