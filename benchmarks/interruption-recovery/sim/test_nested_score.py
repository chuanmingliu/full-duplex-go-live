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

    def hear(self, seconds, text):
        self.events.append(dict(turn="a", at_s=seconds, text=text,
                                msg="transcript: assistant segment started"))

    def test_split_amount_and_intro_are_separate(self):
        self.hear(11, "一共一万零")
        self.hear(12, "五百四十一元。")
        q = quote_summary(self.call, self.events)
        self.assertEqual(q["ready_to_dispatch_ms"], 3999)
        self.assertEqual(q["ready_to_callback_ms"], 4500)
        self.assertEqual(q["ready_to_amount_segment_ms"], 6000)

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

    def test_non_quote(self):
        self.assertEqual(quote_summary({}, self.events)["amount_status"], "not_requested")


if __name__ == "__main__":
    unittest.main()
