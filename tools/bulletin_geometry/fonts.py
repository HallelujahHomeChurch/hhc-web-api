"""Extract embedded font names only; never export font bytes or page content."""
import hashlib
import json
import logging
import resource
import struct
import sys

from pypdf import PdfReader
from pypdf.generic import (ArrayObject, DictionaryObject, IndirectObject, NameObject,
                           NumberObject, TextStringObject)


def font_names(data):
    if len(data) < 12 or len(data) > 16 << 20 or data[:4] not in (b'\0\1\0\0', b'true'):
        return []
    count = struct.unpack_from('>H', data, 4)[0]
    if count > 256 or 12 + count * 16 > len(data):
        return []
    for offset in range(12, 12 + count * 16, 16):
        tag, _, start, size = struct.unpack_from('>4sIII', data, offset)
        if tag != b'name':
            continue
        if size < 6 or start + size > len(data):
            return []
        table = data[start:start + size]
        fmt, entries, strings = struct.unpack_from('>HHH', table)
        if fmt not in (0, 1) or entries > 1024 or 6 + entries * 12 > len(table):
            return []
        names = set()
        for position in range(6, 6 + entries * 12, 12):
            platform, encoding, _, name_id, length, relative = struct.unpack_from('>HHHHHH', table, position)
            if name_id not in (1, 6) or length > 512:
                continue
            begin, end = strings + relative, strings + relative + length
            if begin < 6 + entries * 12 or end > len(table):
                return []
            if platform == 0 or (platform == 3 and encoding in (0, 1, 10)):
                codec = 'utf-16-be'
            elif platform == 1 and encoding == 0:
                codec = 'mac-roman'
            else:
                continue
            try:
                name = table[begin:end].decode(codec).strip()
            except UnicodeError:
                continue
            if name and len(name) <= 128 and all(c.isprintable() for c in name):
                names.add(name)
        return sorted(names)
    return []


def page_fonts(reader):
    if len(reader.pages) > 40:
        raise ValueError('page_limit')
    pages = []
    for page in reader.pages:
        fonts, seen = {}, set()

        def visit(resources, depth=0):
            if depth > 12 or len(seen) > 1024:
                raise ValueError('resource_limit')
            resources = resources.get_object()
            if id(resources) in seen:
                return
            seen.add(id(resources))
            for ref in resources.get('/Font', {}).values():
                font = ref.get_object()
                alias = str(font.get('/BaseFont', '')).removeprefix('/')
                if not alias or len(alias) > 128:
                    continue
                descendant = font.get('/DescendantFonts', [font])[0].get_object()
                descriptor = descendant.get('/FontDescriptor', {})
                descriptor = descriptor.get_object() if hasattr(descriptor, 'get_object') else descriptor
                stream = descriptor.get('/FontFile2')
                names = font_names(stream.get_object().get_data()) if stream else []
                # One alias naming different font resources is not safe evidence.
                fonts[alias] = names if alias not in fonts or fonts[alias] == names else []
                if len(fonts) > 256:
                    raise ValueError('font_limit')
            for ref in resources.get('/XObject', {}).values():
                obj = ref.get_object()
                if obj.get('/Subtype') == '/Form' and '/Resources' in obj:
                    visit(obj['/Resources'], depth + 1)

        visit(page.get('/Resources', {}))
        pages.append(fonts)
    return pages


def _require(condition):
    if not condition:
        raise ValueError('unsupported_form')


def _dictionary(obj, keys, *, reference=False):
    if reference:
        _require(type(obj) is IndirectObject)
        obj = obj.get_object()
    _require(type(obj) is DictionaryObject and set(obj) == set(keys))
    return obj


def _verify_default_resources(resources):
    # The archived exports share this exact default encoding and two standard
    # Type 1 fonts. Reject streams, custom fonts, extra entries or new aliases.
    dr = _dictionary(resources, ('/Encoding', '/Font'))
    enc = _dictionary(dr.get('/Encoding'), ('/PDFDocEncoding',))
    ref = enc.get('/PDFDocEncoding')
    table = _dictionary(ref, ('/Type', '/Differences'), reference=True)
    _require(type(table.get('/Type')) is NameObject and table['/Type'] == '/Encoding')
    diff = table.get('/Differences')
    _require(type(diff) is ArrayObject and len(diff) == 140)
    _require(all(type(v) in (NameObject, NumberObject) and not any(c.isspace() for c in str(v))
                 for v in diff))
    canonical = ' '.join(map(str, diff)).encode('ascii')
    _require(hashlib.sha256(canonical).hexdigest() ==
             'cc0b25b54b87174bdc9b5fe987c122c645c3424127fc532b97362479002130f1')
    fonts = _dictionary(dr.get('/Font'), ('/Helv', '/ZaDb'))
    for alias, base in (('/Helv', '/Helvetica'), ('/ZaDb', '/ZapfDingbats')):
        names = {'/Name': alias, '/BaseFont': base, '/Type': '/Font', '/Subtype': '/Type1'}
        keys = set(names)
        if alias == '/Helv':
            keys.add('/Encoding')
        font = _dictionary(fonts.get(alias), keys, reference=True)
        _require(all(type(font.get(k)) is NameObject and font[k] == v for k, v in names.items()))
        if alias == '/Helv':
            _require(type(font.get('/Encoding')) is IndirectObject and font.get('/Encoding') == ref)


def _verify_links(reader):
    count = 0
    for page in reader.pages:
        if '/Annots' not in page:
            continue
        annots = page['/Annots']
        _require(type(annots) is ArrayObject)
        count += len(annots)
        _require(count <= 2)
        for ref in annots:
            link = ref.get_object()
            _require(type(link) is DictionaryObject and link.get('/Subtype') == '/Link')
            _require(not set(link) - {'/Type', '/Subtype', '/Rect', '/A', '/BS', '/Border',
                                      '/F', '/H', '/StructParent'})
            action = link['/A']
            _require(type(action) is DictionaryObject and set(action) in (
                {'/S', '/URI'}, {'/Type', '/S', '/URI'}))
            _require(action.get('/S') == '/URI' and action.get('/Type', '/Action') == '/Action'
                     and type(action.get('/URI')) is TextStringObject)
    _require(count in (0, 2))


def _verify_no_fields(reader):
    # Inspect also orphan widgets and direct nested dictionaries. Do not
    # follow references recursively or decompress page/image content.
    refs = [(n, gen) for gen, entries in reader.xref.items() for n in entries if n]
    refs.extend((n, 0) for n in reader.xref_objStm)
    _require(0 < len(refs) <= 20000)
    remaining = 1000000

    def inspect(obj, depth):
        nonlocal remaining
        remaining -= 1
        _require(remaining >= 0 and depth <= 32)
        if isinstance(obj, DictionaryObject):
            _require(not {'/FT', '/XFA', '/AA', '/OpenAction', '/JS', '/JavaScript'} & obj.keys())
            # An indirect subtype must not conceal an otherwise orphan widget.
            _require(not isinstance(obj.get('/Subtype'), IndirectObject))
            _require(obj.get('/Subtype') != '/Widget' and obj.get('/Type') != '/Sig')
            for value in obj.values():
                inspect(value, depth + 1)
        elif isinstance(obj, ArrayObject):
            for value in obj:
                inspect(value, depth + 1)

    for number, generation in refs:
        inspect(reader.get_object(IndirectObject(number, generation, reader)), 0)


def verify_empty_form(reader):
    _require(reader.strict and not reader.is_encrypted and 4 <= len(reader.pages) <= 40)
    root = reader.trailer['/Root']
    _require(not {'/Names', '/Perms'} & root.keys())
    form = _dictionary(root.get('/AcroForm'), ('/Fields', '/DA', '/DR'), reference=True)
    _require(type(form.get('/Fields')) is ArrayObject and len(form['/Fields']) == 0)
    _require(type(form.get('/DA')) is TextStringObject and form['/DA'] == '/Helv 0 Tf 0 g ')
    _verify_default_resources(form.get('/DR'))
    _verify_links(reader)
    _verify_no_fields(reader)


if __name__ == '__main__':
    resource.setrlimit(resource.RLIMIT_AS, (384 << 20, 384 << 20))
    resource.setrlimit(resource.RLIMIT_CPU, (30, 30))
    logging.disable(logging.CRITICAL)
    try:
        if len(sys.argv) == 3 and sys.argv[1] == '--verify-empty-form':
            verify_empty_form(PdfReader(sys.argv[2], strict=True))
            print('empty-acroform')
            sys.exit(0)
        if len(sys.argv) != 2:
            sys.exit(1)
        result = json.dumps(page_fonts(PdfReader(sys.argv[1])), ensure_ascii=True)
        if len(result) > 64 << 10:
            raise ValueError('output_limit')
        print(result)
    except Exception:
        sys.exit(1)  # Never log private PDF content or paths.
