import unittest
from history import Line, classify_titles, locate_back, split_sections, LayoutError


class HistoryTest(unittest.TestCase):
    def test_service_table_moves_both_directions(self):
        for top in (421, 476, 504, 548):
            lines = [Line(60, 110, 180, 128, "公佈欄"),
                     Line(130, top, 430, top + 14, "✦ 主日敬拜 服事表 ✦"),
                     Line(60, 600, 280, 612, "private")]
            report = locate_back(lines, 842, [])
            self.assertEqual(report["status"], "located")
            self.assertLess(report["stop"], top)
            self.assertNotIn("private", str(report))

    def test_ambiguous_or_crossing_boundaries(self):
        anchor = Line(120, 504, 400, 520, "主日敬拜服事表")
        for lines, images in [([], []), ([anchor, anchor], []),
                              ([anchor, Line(10, 489, 70, 507, "overlap")], []),
                              ([anchor], [(490, 600)]),
                              ([Line(60, 120, 400, 140, "主日敬拜服事表")], []),
                              ([Line(60, 504, 400, 520, "請參閱主日敬拜服事表")], []),
                              ([Line(60, 300, 420, 315, "出席統計"), anchor], [])]:
            self.assertNotEqual(locate_back(lines, 842, images)["status"], "located")

    def test_tilde_at_end_of_prose(self):
        lines = [Line(69, 277, 302, 292, "信息標題～牧師"),
                 Line(96, 295, 528, 312, "詩篇一至三～節選"),
                 Line(68, 314, 529, 330, "接續的文字。")]
        self.assertEqual(classify_titles(lines, 595), [0])
        with self.assertRaises(LayoutError):
            classify_titles([lines[0], Line(69, 295, 244, 314, "另一篇～講員")], 595)

    def test_hymn_page_keeps_continuation(self):
        lines = [Line(68, 71, 520, 87, "接續上篇"), Line(68, 100, 130, 119, "小組詩歌"),
                 Line(68, 126, 200, 143, "1.第一首"), Line(320, 126, 470, 143, "2.第二首")]
        self.assertEqual(split_sections(lines), 1)
        for bad in [lines[:1], lines + [lines[1]], [Line(60, 90, 260, 108, "跨區")] + lines[1:]]:
            with self.assertRaises(LayoutError):
                split_sections(bad)

    def test_stable_ids_and_cross_page_references_without_text(self):
        from history import article_index
        title = (4, Line(69, 277, 302, 292, "信息標題～牧師"))
        body = (5, Line(96, 295, 528, 312, "private"))
        wide = (9, Line(69, 402, 528, 419, "較長的完整篇名～講員"))
        pages = [(2, 595, [title, body]), (3, 595, [body, wide, (10, Line(68, 420, 508, 435, "more"))])]
        articles = article_index("a"*64, pages)
        self.assertEqual(len(articles), 2)
        self.assertEqual(articles[0]["body"], [[2, 5], [3, 5]])
        self.assertEqual(articles[1]["title"], [3, 9])
        self.assertNotIn("private", str(articles))
        self.assertNotEqual(articles[0]["id"], article_index("b"*64, pages)[0]["id"])
        for bad in [[(2, 595, [body])], [(2, 595, [title])], [(2, 595, [title, body, body])],
                    [pages[0], (4, 595, [body])], [(2, 595, [body, title])],
                    [(2, 595, [title]), (3, 595, [title, body])]]:
            with self.assertRaises(LayoutError):
                article_index("a"*64, bad)
