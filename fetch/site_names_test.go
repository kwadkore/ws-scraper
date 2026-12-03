package fetch

import "testing"

func TestCleanSiteName(t *testing.T) {
	// Raw names are from the Japanese site's promo listing and expansion list.
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "plain name",
			raw:  " 『月刊ブシロード』2017年4月号付録 ",
			want: "『月刊ブシロード』2017年4月号付録",
		},
		{
			name: "linked name keeps its text",
			raw:  `<a href=http://www.nelke.co.jp/stage/kemono-friends/>舞台「けものフレンズ」</a>来場特典`,
			want: "舞台「けものフレンズ」来場特典",
		},
		{
			name: "quoted link inside text",
			raw:  `PC用ゲーム<a href="http://key.visualarts.gr.jp/summer/">「Summer Pockets」</a>初回限定版特典`,
			want: "PC用ゲーム「Summer Pockets」初回限定版特典",
		},
		{
			name: "line breaks become spaces",
			raw:  `<a href=http://www.machiasobi.com/>マチ★アソビvol.8<br />JR四国記念切符向け特製切符ホルダー封入</a>＆ufotable cafeイベント配布`,
			want: "マチ★アソビvol.8 JR四国記念切符向け特製切符ホルダー封入＆ufotable cafeイベント配布",
		},
		{
			name: "end-tag line breaks",
			raw:  "ウマ娘 プリティーダービー プロテインバー付録PRカード</br>●先行販売：10月18日(土)・19日(日)</br>●商品発売：2025年10月31日(金)",
			want: "ウマ娘 プリティーダービー プロテインバー付録PRカード ●先行販売：10月18日(土)・19日(日) ●商品発売：2025年10月31日(金)",
		},
		{
			name: "struck-out correction",
			raw:  `2021年<s>6月度</s><font color="crimson">5月度</font>ショップ大会 参加賞`,
			want: "2021年5月度ショップ大会 参加賞",
		},
		{
			name: "struck-out subtitle",
			raw:  "かぐや様は告らせたい？<s>～天才たちの恋愛頭脳戦～</s>",
			want: "かぐや様は告らせたい？",
		},
		{
			name: "note line",
			raw:  "劇場サンプリング<br />※サンプリングは終了しました。",
			want: "劇場サンプリング",
		},
		{
			name: "note after a link",
			raw:  `<a href=http://hobbyjapan.co.jp/kidani/>1/4発売 木谷高明著「煽動者 徹底プロモーション 仕掛人の哲学」限定版特典</a><font color=yellow>※大会では使用できません</font>`,
			want: "1/4発売 木谷高明著「煽動者 徹底プロモーション 仕掛人の哲学」限定版特典",
		},
		{
			name: "yellow note without a mark",
			raw:  "うーさーのその日暮らし 発売記念大会 参加賞<br /><font color=yellow>このカードは公式・公認大会では使用できません。</font>",
			want: "うーさーのその日暮らし 発売記念大会 参加賞",
		},
		{
			name: "plain line breaks",
			raw:  "A<br>B<BR/>C",
			want: "A B C",
		},
		{
			name: "other struck-out tags",
			raw:  "A<del>x</del><strike>y</strike>B",
			want: "AB",
		},
		{
			name: "note mid-line ends at the line break",
			raw:  "限定版特典 ※大会では使用できません<br />発売記念大会 参加賞",
			want: "限定版特典 発売記念大会 参加賞",
		},
		{
			name: "note ends at a newline",
			raw:  "限定版特典\n※大会では使用できません\n参加賞",
			want: "限定版特典 参加賞",
		},
		{
			name: "name that is only a note",
			raw:  "※大会では使用できません",
			want: "※大会では使用できません",
		},
		{
			name: "name that is only yellow text",
			raw:  "<font color=yellow>参加賞</font>",
			want: "参加賞",
		},
		{
			name: "name that is only struck out",
			raw:  "<s>参加賞</s>",
			want: "参加賞",
		},
		{
			name: "entities",
			raw:  "ブースターパック「D.S. -Dal Segno-」&amp;「D.C.Ⅲ」&#038;&nbsp;more",
			want: "ブースターパック「D.S. -Dal Segno-」&「D.C.Ⅲ」& more",
		},
		{
			name: "bare ampersand",
			raw:  "[TD]D4DJ Groovy Mix Merm4id & 燐舞曲",
			want: "[TD]D4DJ Groovy Mix Merm4id & 燐舞曲",
		},
		{
			name: "angle brackets that aren't a tag",
			raw:  "<物語>シリーズ セカンドシーズン",
			want: "<物語>シリーズ セカンドシーズン",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanSiteName(tt.raw); got != tt.want {
				t.Errorf("cleanSiteName(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}
