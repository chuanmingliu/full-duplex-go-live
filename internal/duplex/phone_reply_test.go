package duplex

import (
	"strings"
	"testing"
	"time"

	"github.com/chuanmingliu/golive/internal/provider/mock"
)

func TestPhoneReplyChannelScope(t *testing.T) {
	for _, tc := range []struct{ input, reply, want string }{
		{"送的救援有次数限制吗？", "嗯，道路救援赠送两次，具体次数以投保页面展示为准哈。", "嗯，道路救援赠送两次，"},
		{"那发票能开吗？", "嗯，发票是可以开的，承保后您在大小翠儿保险APP或小程序里就能申请电子发票哈。", "嗯，发票是可以开的，"},
		{"发票在APP里怎么开？", "在APP里选发票申请。", "在APP里选发票申请。"},
		{"那电子发票呢？怎么开？", "电子发票可以在保险APP里申请。", "电子发票可以在保险APP里申请。"},
		{"电子发票怎么开？", "电子发票在保险小程序里开具，填好抬头即可。", "电子发票在保险小程序里开具，填好抬头即可。"},
		{"电子发票怎么申请？", "您在APP里点开发票申请。微信里还有报价链接。", "您在APP里点开发票申请。"},
		{"如何下载电子保单？", "在保单页面选择下载。您再看看报价小程序。", "在保单页面选择下载。"},
		{"保单在哪里打印？", "保单在APP里下载后打印，您再加微信。", "保单在APP里下载后打印，"},
		{"怎么补开收据？", "在收据页面申请补开。", "在收据页面申请补开。"},
		{"发票在APP里怎么开？", "在APP里选发票申请。您加一下我的微信。", "在APP里选发票申请。"},
		{"不用小程序，发票怎么开？", "可以联系人工客服。也能在小程序开。", "可以联系人工客服。"},
		{"那电子发票能开吗？", "电子发票可以在APP里开具。", "您还有哪儿想了解的？"},
		{"有电子发票吗？", "电子发票，您微信里点开就能看到。", "您还有哪儿想了解的？"},
		{"保额怎么申请？", "按合同约定申请。您去小程序看。", "按合同约定申请。"},
		{"先记下了", "行，那这个方案先给您留着。您微信里应该收到报价链接了，点开就能看到。", "行，那这个方案先给您留着。"},
		{"不用微信", "两档差225元。您点开报价小程序就行。", "两档差225元。"},
		{"明白了", "嗯，那您微信里点开报价小程序。", "您还有哪儿想了解的？"},
		{"在听。", "好的，那您点开报价小程序。", "刚才哪一点需要我再说说？"},
		{"出险会怎样", "要看出险次数。具体以报价页面显示为准。", "要看出险次数。"},
		{"车损险怎么算", "保额按车辆价值定。", "保额按车辆价值定。"},
		{"微信链接怎么打开？", "在微信里点开报价链接。", "在微信里点开报价链接。"},
		{"进度怎么查？", "进度可以在APP里查看。", "进度可以在APP里查看。"},
		{"进度在哪能查到？", "在服务页面查看进度。", "在服务页面查看进度。"},
		{"我自己在哪儿改？", "联系方式可以在个人信息页面修改。", "联系方式可以在个人信息页面修改。"},
		{"电话里讲，进度怎么查？", "可以咨询客服。您去小程序看。", "可以咨询客服。"},
		{"进度有变化吗？", "还没变化。您在微信里查看。", "还没变化。"},
		{"发票怎么查看？", "您点开页面。", "您点开页面。"},
		{"不用发链接，电话里讲。", "车损险保自己的车。您可以打开页面。", "车损险保自己的车。"},
	} {
		for _, parts := range [][]string{{tc.reply}, strings.Split(tc.reply, "")} {
			f := newPhoneReply(blockChannelPitch(tc.input), tc.input)
			var got string
			for _, p := range parts {
				got += f.push(p, false)
			}
			got += f.finish(tc.input, true)
			if got != tc.want {
				t.Errorf("%s: got %q want %q", tc.input, got, tc.want)
			}
		}
	}
}

func TestPhoneReplyStreamsUnrelatedFirstClause(t *testing.T) {
	for _, word := range []string{"保额", "理赔", "车损险"} {
		f := newPhoneReply(true, "保额是什么意思？")
		if got := f.push(word, false); got != word {
			t.Fatalf("held first word %q, emitted %q", word, got)
		}
	}
}

func TestPhoneReplyPrepareDuringFinalWait(t *testing.T) {
	opts := quoteConfig()
	opts.Cfg.Duplex.SpeculativeStableMS = 500
	opts.Cfg.Duplex.SpeculativeEagerMS = 500
	opts.Cfg.Duplex.SpeculativeSettleMS = 60
	rate := opts.Cfg.ClientRate
	c := newCollector(rate)
	asr := newTrailingASR("保额是什么意思")
	asr.msPerRune = 110
	asr.partialLag = 10 * time.Millisecond
	asr.finalDelay = 600 * time.Millisecond
	e := startQuoteEngine(t, opts, Deps{ASR: asr, LLM: mock.NewLLM(), Emit: c.emit}, &slowQuote{})
	speak(e, rate, 1200)
	pause(e, rate, 320)
	if len(c.speculativeHints()) == 0 || len(finalInputTranscripts(c)) != 0 || len(c.taskEvents()) != 0 || c.audioMS() != 0 {
		t.Fatalf("expected speculative work only while waiting for ASR, got %v, finals %v, audio_ms %v", c.speculativeHints(), finalInputTranscripts(c), c.audioMS())
	}
}

func TestQuoteStatusTiedToRunningCalculation(t *testing.T) {
	e, task, _, turn := coalescedQuote(t)
	turn.Transcript = "我等你报价。"
	if e.quoteStatusReply(turn) == "" {
		t.Fatal("missed wait acknowledgement")
	}
	turn.Transcript = "我等你报价，保额是什么意思？"
	if e.quoteStatusReply(turn) != "" {
		t.Fatal("suppressed an independent question")
	}
	turn.Transcript = "好的，我等您。"
	e.onTaskDone(task)
	if e.quoteStatusReply(turn) != "" {
		t.Fatal("a queued result is no longer calculating")
	}
}
