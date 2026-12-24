"""Price timing is independent of conversational first-content latency."""
import unittest

from nested_score import quote_summary


class QuoteTimingTest(unittest.TestCase):
    def setUp(self):
        task = dict(tool="quote_total", task="t1")
        self.call = {"quotation": [
            dict(task, kind="asked", t_s=3),
            dict(task, kind="quote", t_s=5, total=10541),
            dict(task, kind="delivered", t_s=9, waited_ms=3999),
        ]}
        self.events = [dict(task, msg="tools: delivering a task's result", turn="a", at_s=9)]
        self.hear(9.5, "算好了，")

    def hear(self, seconds, text, turn="a"):
        self.events.append(dict(turn=turn, at_s=seconds, text=text,
                                msg="transcript: assistant segment started"))

    def cut(self, seconds, turn="a"):
        self.events.append(dict(turn=turn, at_s=seconds, msg="speak: turn truncated"))

    def resume(self, seconds, turn, task="t1"):
        self.events.append(dict(task=task, turn=turn, at_s=seconds,
                                msg="tools: resuming interrupted quote total"))

    def finish(self, seconds, turn):
        self.events.append(dict(turn=turn, at_s=seconds, msg="speak: turn complete"))

    def progress(self, seconds, turn, task="t1", status="complete", reason="total_played", **fields):
        self.events.append(dict(turn=turn, at_s=seconds, task=task, status=status, reason=reason,
                                msg="quote: delivery progress", **fields))

    def test_split_amount_and_intro_are_separate(self):
        self.hear(11, "一共一万零")
        self.hear(12, "五百四十一元。")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["ready_to_dispatch_ms"], 3999)
        self.assertEqual(q["ready_to_callback_ms"], 4500)
        self.assertEqual(q["ready_to_amount_segment_ms"], 6000)
        self.assertEqual(q["amount_turn"], "a")
        self.assertEqual(q["amount_playbacks"], 1)

    def test_cut_segment_is_unverified(self):
        self.hear(11, "一共10,541元。")
        self.events.append(dict(turn="a", at_s=11.1, msg="speak: turn truncated"))
        self.hear(12, "10541元。")
        q = quote_summary(self.call, self.events)
        self.assertIsNone(q["amount_segment_s"])
        self.assertEqual(q["amount_status"], "unverified_cut")

    def test_wrong_price_does_not_count(self):
        self.hear(11, "110541元。")
        self.assertIsNone(quote_summary(self.call, self.events)["amount_segment_s"])

    def test_linked_resume_keeps_original_callback_and_counts_once(self):
        self.cut(10)
        self.resume(13, "b")
        self.resume(13, "b")  # Two markers do not imply two playbacks.
        self.hear(14, "总共10,", "b")
        self.hear(15, "541元。", "b")
        self.finish(16, "b")
        self.progress(16, "b")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["callback_s"], 9.5)
        self.assertEqual(q["amount_status"], "segment_played")
        self.assertEqual(q["amount_turn"], "b")
        self.assertEqual(q["amount_segment_s"], 14)
        self.assertEqual(q["ready_to_amount_segment_ms"], 9000)
        self.assertEqual(q["resume_turns"], ["b"])
        self.assertEqual(q["inline_turns"], [])
        self.assertEqual(q["amount_playbacks"], 1)
        self.assertEqual(q["deliveries"], 1)

    def test_inline_total_in_followup_is_verified_once(self):
        self.cut(10)
        self.progress(10, "a", status="interrupted", reason="total_interrupted")
        self.hear(11.225, "交强险是必须买的，", "b")
        self.hear(12.603, "这个方案里已经包含了。总价是10541元。", "b")
        self.finish(16.493, "b")
        self.progress(16.493, "b")
        self.progress(16.493, "b")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["callback_s"], 9.5)
        self.assertEqual(q["amount_segment_s"], 12.603)
        self.assertEqual(q["ready_to_amount_segment_ms"], 7603)
        self.assertEqual(q["amount_turn"], "b")
        self.assertEqual(q["amount_status"], "segment_played")
        self.assertEqual(q["amount_playbacks"], 1)
        self.assertEqual(q["deliveries"], 1)
        self.assertEqual(q["resume_turns"], [])
        self.assertEqual(q["inline_turns"], ["b"])

    def test_inline_total_requires_task_link_amount_and_playback(self):
        self.cut(10)
        self.hear(11, "总价是10541元。", "b")
        self.finish(13, "b")
        self.progress(13, "b", task="t2")
        self.progress(13, "b", reason="other")
        self.progress(13, "b", status="interrupted")
        self.hear(14, "总价是10542元。", "c")
        self.finish(16, "c")
        self.progress(16, "c")
        self.hear(17, "总价是10541元。", "d")
        self.cut(17.1, "d")
        self.progress(17.1, "d")
        self.hear(18, "总价是10541元。", "e")
        self.progress(18, "e")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["amount_status"], "unverified_cut")
        self.assertEqual(q["amount_playbacks"], 0)
        self.assertEqual(q["inline_turns"], [])

    def test_inline_price_can_finish_before_coverage(self):
        self.cut(10)
        self.hear(11, "交强险已经包含了。总价是10541元。", "b")
        self.finish(14, "b")
        self.progress(14, "b", status="interrupted", coverage_remaining="3")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["inline_turns"], ["b"])
        self.assertEqual(q["resume_turns"], [])
        self.assertEqual(q["amount_playbacks"], 1)
        self.assertEqual(q["amount_segment_s"], 11)

    def test_interrupted_progress_still_requires_price_proof_and_remaining_coverage(self):
        self.cut(10)
        self.hear(11, "总价是10541元。", "b")
        self.finish(13, "b")
        for count in (0, "0", "-3", "invalid", True):
            self.progress(13, "b", status="interrupted", coverage_remaining=count)
        self.progress(13, "b", status="interrupted", reason="total_interrupted", coverage_remaining=3)
        self.hear(14, "总价是10542元。", "c")
        self.finish(16, "c")
        self.progress(16, "c", status="interrupted", coverage_remaining=3)
        self.hear(17, "总价是10541元。", "d")
        self.progress(18, "d", status="interrupted", coverage_remaining=3)
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["inline_turns"], [])
        self.assertEqual(q["amount_status"], "unverified_cut")
        self.assertEqual(q["amount_playbacks"], 0)

    def test_recut_waits_for_new_playback_proof(self):
        self.cut(10)
        self.resume(12, "b")
        self.hear(13, "一共10541元。", "b")
        self.cut(13.1, "b")
        self.hear(14, "10541元。", "b")  # Already queued when cut.
        self.resume(17, "c")
        self.hear(18, "一共一万零五百四十一元。", "c")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["amount_status"], "unverified_cut")
        self.assertEqual(q["amount_playbacks"], 0)
        self.finish(21, "c")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["amount_segment_s"], 18)
        self.assertEqual(q["amount_playbacks"], 1)
        self.assertEqual(q["amount_turn"], "c")
        self.assertEqual(q["resume_turns"], ["b", "c"])

    def test_unrelated_and_fragmented_totals_do_not_count(self):
        self.hear(10, "总共10")
        self.hear(11, "稍等。")
        self.cut(11.2)
        self.hear(12, "10541元。", "other")
        self.finish(13, "other")
        self.resume(14, "another", task="t2")
        self.hear(15, "10541元。", "another")
        self.finish(16, "another")
        self.resume(17, "b")
        self.hear(18, "541元。", "b")
        self.finish(19, "b")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["amount_playbacks"], 0)
        self.assertIsNone(q["amount_turn"])
        self.assertEqual(q["resume_turns"], ["b"])

    def test_reports_a_genuine_repeated_total(self):
        self.hear(10, "10541元。")
        self.hear(11, "后面还有。")
        self.cut(11.5)
        self.resume(14, "b")
        self.hear(15, "还是10541元。", "b")
        self.finish(17, "b")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["amount_segment_s"], 10)
        self.assertEqual(q["amount_turn"], "a")
        self.assertEqual(q["amount_playbacks"], 2)

    def test_non_quote(self):
        self.assertEqual(quote_summary({}, self.events)["amount_status"], "not_requested")


if __name__ == "__main__":
    unittest.main()
