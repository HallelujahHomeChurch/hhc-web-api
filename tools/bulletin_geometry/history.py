"""Private historical geometry analysis. No release or permission decisions.

Line indices refer to the supplied physical page order. The caller must retain
the verified PDF checksum and page number with every result. No back-page text
is returned, even when the service table appears in the expected position.
"""
from dataclasses import dataclass
import hashlib
import math
import re
import unicodedata


class LayoutError(ValueError):
    pass


@dataclass(frozen=True)
class Line:
    left: float
    top: float
    right: float
    bottom: float
    text: str

    def __post_init__(self):
        if not (0 <= self.left < self.right <= 1000 and 0 <= self.top < self.bottom <= 1200):
            raise LayoutError("invalid_box")

    @property
    def key(self):
        return "".join(unicodedata.normalize("NFKC", self.text).split()).replace("∼", "~").replace("〜", "~")


def locate_back(lines, height, images):
    """Return a conservative review coordinate, never a crop or release mask."""
    if not 790 <= height <= 844:
        raise LayoutError("unsupported_page")
    label = "主日敬拜服事表"
    hits = [s for s in lines if label in s.key]
    if len(hits) != 1:
        return {"status": "missing" if not hits else "ambiguous"}
    marker = hits[0]
    if (marker.key.count(label) != 1 or not re.match(r"^[^\w]{0,3}主日敬拜服事表", marker.key)
            or not .48 * height <= marker.top <= .67 * height):
        return {"status": "unexpected_marker"}
    # Keep the ornaments immediately above the table out of the review area.
    stop = marker.top - 4
    for line in lines:
        if line.bottom > height:
            return {"status": "overflow"}
        if line.top < stop < line.bottom:
            return {"status": "crossing_text"}
        if line.top < marker.top and re.search(
                r"服事表|奉獻(明細|徵信|統計|芳名)|出席(統計|人數)|收支明細|匯款帳號", line.key):
            return {"status": "earlier_table"}
    for top, bottom in images:
        if not 0 <= top < bottom <= height or top < stop < bottom:
            return {"status": "crossing_image"}
    return {"status": "located", "stop": stop}


def classify_titles(lines, width):
    """Identify possible section starts in one ordered stream of body lines."""
    if not math.isfinite(width) or not 594 <= width <= 613:
        raise LayoutError("unsupported_page")
    titles = []
    for index, line in enumerate(lines):
        # A full-width prose line often ends in a verse range or quoted phrase.
        if line.left >= width * .24:
            continue
        if re.fullmatch(r"[^~:。]{2,45}(?:~[^~:。]{2,30})?~[一-鿿]{2,6}(?:\([^()]{1,10}\))?", line.key):
            if titles and index == titles[-1] + 1:
                if line.right >= width * .87 and lines[index-1].right < width * .87:
                    continue
                raise LayoutError("consecutive_titles")
            titles.append(index)
    return titles


def split_sections(lines):
    """Locate a single song heading after any continuation of the prior article."""
    hits = [i for i, line in enumerate(lines) if line.key in ("小組詩歌", "小家詩歌")]
    if len(hits) != 1:
        raise LayoutError("uncertain_hymn_heading")
    index = hits[0]
    if (index == len(lines) - 1 or any(s.bottom > lines[index].top for s in lines[:index])
            or any(s.top < lines[index].top for s in lines[index+1:])):
        raise LayoutError("uncertain_hymn_boundary")
    return index


def article_index(checksum, pages):
    """Group private line references without copying text into a report.

    Input pages are (number, width, [(source_line_id, Line), ...]). Supply
    only approved body regions, without headers, footers or the song heading.
    Gaps are not continuations. A page can be empty only at the song boundary,
    which callers should omit if there is no continuation.
    """
    if not re.fullmatch("[0-9a-f]{64}", checksum) or not 1 <= len(pages) <= 38:
        raise LayoutError("invalid_source")
    articles = []
    for expected, (number, width, rows) in enumerate(pages, 2):
        if (number != expected or not rows or len(rows) > 10000
                or len({key for key, _ in rows}) != len(rows)):
            raise LayoutError("invalid_page")
        lines = [line for _, line in rows]
        starts = set(classify_titles(lines, width))
        for index, (key, line) in enumerate(rows):
            if (type(key) is not int or key < 1 or not line.text.strip()
                    or line.right > width or index and line.top < lines[index-1].top):
                raise LayoutError("invalid_row")
            if index in starts:
                if articles and not articles[-1]["body"]:
                    raise LayoutError("empty_article")
                identity = f"{checksum}:{number}:{key}".encode()
                articles.append({"id": hashlib.sha256(identity).hexdigest()[:32],
                                 "title": [number, key], "body": []})
            elif not articles:
                raise LayoutError("unassigned_leading_text")
            else:
                articles[-1]["body"].append([number, key])
    if not articles or not articles[-1]["body"]:
        raise LayoutError("empty_article")
    return articles
