package duplex

import "testing"

func TestQuoteGuardSpokenFraction(t *testing.T) {
	for _, tc := range []struct{ spoken, want string }{
		{"行，总保费一万一千零八十八块二。", "行，总保费一万一千零八十八块二。"},
		{"行，总保费11088块2。", "行，总保费11088块2。"},
		{"行，总保费一万零五百四十一块二。", "行，总保费11088.2元。"},
		{"总价11088块3，其他不变。", "总价11088.2元，其他不变。"},
		{"总价一万一千零八十八元二角。", "总价一万一千零八十八元二角。"},
		{"总价11088.2元。", "总价11088.2元。"},
	} {
		t.Run(tc.spoken, func(t *testing.T) {
			g := &quoteSpeechGuard{facts: &quoteSpeechFacts{ready: true, total: "11088.2"}}
			var got string
			for _, r := range tc.spoken {
				got += g.push(string(r), false)
			}
			got += g.push("", true)
			if got != tc.want {
				t.Errorf("%q => %q, want %q", tc.spoken, got, tc.want)
			}
		})
	}
}

func TestQuoteGuardSpokenFractionBoundaries(t *testing.T) {
	for _, tc := range []struct{ total, spoken, want string }{
		{"4543.2", "总价4543块２", "总价4543块２"},
		{"4543.2", "总价4543块两！", "总价4543块两！"},
		{"4543.2", "总价4543块二；其他不变。", "总价4543块二；其他不变。"},
		{"4543.2", "总价是4,543块2。", "总价是4,543块2。"},
		{"4543.2", "总价4543块二角。", "总价4543块二角。"},
		{"4543.21", "总价4543元二角一分。", "总价4543元二角一分。"},
		{"4543.02", "总价4543块二。", "总价4543.02元。"},
		{"4543.02", "总价4543块二分。", "总价4543块二分。"},
		{"4543", "总价4543块二。", "总价4543元。"},
		{"4543", "总价4543块2人分摊。", "总价4543块2人分摊。"},
		{"4543", "总价4543块二至三天生效。", "总价4543块二至三天生效。"},
		{"4543", "总价4543块二十天后生效。", "总价4543块二十天后生效。"},
		{"4543", "总价4543块2-3天生效。", "总价4543块2-3天生效。"},
		{"4543", "总价4543块24小时生效。", "总价4543块24小时生效。"},
		{"4543", "总价4543块，二。", "总价4543块，二。"},
		{"4543", "总价4543块。二是理赔。", "总价4543块。二是理赔。"},
		{"4543", "总价4543元2。", "总价4543元2。"},
		{"4543.2", "总价4200块，二是理赔。", "总价4543.2元，二是理赔。"},
		{"4543.2", "总价4200块二，另有3份。", "总价4543.2元，另有3份。"},
		{"4543.2", "总价4200块二\n其他不变。", "总价4543.2元\n其他不变。"},
		{"4543.2", "去年总价4200块二。", "去年总价4200块二。"},
	} {
		t.Run(tc.total+tc.spoken, func(t *testing.T) {
			for i := range tc.spoken {
				g := &quoteSpeechGuard{facts: &quoteSpeechFacts{ready: true, total: tc.total}}
				got := g.push(tc.spoken[:i], false) + g.push(tc.spoken[i:], true)
				if got != tc.want {
					t.Fatalf("split=%d %q => %q, want %q", i, tc.spoken, got, tc.want)
				}
			}
		})
	}
}
