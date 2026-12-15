import io
import struct
import unittest

from pypdf import PdfReader, PdfWriter
from pypdf.generic import (ArrayObject, DecodedStreamObject, DictionaryObject,
                           NameObject, NumberObject, TextStringObject)

from fonts import font_names, page_fonts, verify_empty_form


def font_data(name):
    encoded = name.encode('utf-16-be')
    table = struct.pack('>HHH', 0, 1, 18) + struct.pack('>HHHHHH', 3, 1, 0x409, 1, len(encoded), 0) + encoded
    return struct.pack('>IHHHH', 0x10000, 1, 0, 0, 0) + struct.pack('>4sIII', b'name', 0, 28, len(table)) + table


class FontsTest(unittest.TestCase):
    def test_embedded_names_are_bound_to_page_and_pdf_alias(self):
        writer = PdfWriter()
        for name in ['DFKai-SB', '全真顏體<']:
            page = writer.add_blank_page(612, 792)
            stream = DecodedStreamObject()
            stream.set_data(font_data(name))
            descriptor = DictionaryObject({NameObject('/FontFile2'): writer._add_object(stream)})
            font = DictionaryObject({NameObject('/BaseFont'): NameObject('/CIDFont+F1'), NameObject('/FontDescriptor'): descriptor})
            page[NameObject('/Resources')] = writer._add_object(DictionaryObject({NameObject('/Font'): writer._add_object(DictionaryObject({NameObject('/F1'): font}))}))
        output = io.BytesIO()
        writer.write(output)
        self.assertEqual(page_fonts(PdfReader(output)), [
            {'CIDFont+F1': ['DFKai-SB']}, {'CIDFont+F1': ['全真顏體<']}])

    def test_malformed_or_unrecognized_sfnt_is_not_guessed(self):
        for value in [b'', b'OTTO' + b'\0' * 50, font_data('DFKai-SB')[:-1]]:
            self.assertEqual(font_names(value), [])


_DIFFERENCES = """
24 /breve /caron /circumflex /dotaccent /hungarumlaut /ogonek /ring /tilde 39 /quotesingle 96
/grave 128 /bullet /dagger /daggerdbl /ellipsis /emdash /endash /florin /fraction /guilsinglleft
/guilsinglright /minus /perthousand /quotedblbase /quotedblleft /quotedblright /quoteleft
/quoteright /quotesinglbase /trademark /fi /fl /Lslash /OE /Scaron /Ydieresis /Zcaron /dotlessi
/lslash /oe /scaron /zcaron 160 /Euro 164 /currency 166 /brokenbar 168 /dieresis /copyright
/ordfeminine 172 /logicalnot /.notdef /registered /macron /degree /plusminus /twosuperior
/threesuperior /acute /mu 183 /periodcentered /cedilla /onesuperior /ordmasculine 188 /onequarter
/onehalf /threequarters 192 /Agrave /Aacute /Acircumflex /Atilde /Adieresis /Aring /AE /Ccedilla
/Egrave /Eacute /Ecircumflex /Edieresis /Igrave /Iacute /Icircumflex /Idieresis /Eth /Ntilde
/Ograve /Oacute /Ocircumflex /Otilde /Odieresis /multiply /Oslash /Ugrave /Uacute /Ucircumflex
/Udieresis /Yacute /Thorn /germandbls /agrave /aacute /acircumflex /atilde /adieresis /aring /ae
/ccedilla /egrave /eacute /ecircumflex /edieresis /igrave /iacute /icircumflex /idieresis /eth
/ntilde /ograve /oacute /ocircumflex /otilde /odieresis /divide /oslash /ugrave /uacute
/ucircumflex /udieresis /yacute /thorn /ydieresis
"""


def _legacy_form_reader(case):
    writer = PdfWriter()
    pages = [writer.add_blank_page(595.22, 842) for _ in range(4)]

    def obj(**pairs):
        return DictionaryObject({NameObject('/' + key): value for key, value in pairs.items()})

    diff = ArrayObject(NameObject(v) if v.startswith('/') else NumberObject(int(v))
                       for v in _DIFFERENCES.split())
    if case == 'custom encoding':
        diff[-1] = NameObject('/unrecognized')
    encoding = writer._add_object(obj(Type=NameObject('/Encoding'), Differences=diff))
    helv = obj(BaseFont=NameObject('/Helvetica'), Type=NameObject('/Font'),
               Subtype=NameObject('/Type1'), Name=NameObject('/Helv'), Encoding=encoding)
    zadb = obj(BaseFont=NameObject('/ZapfDingbats'), Type=NameObject('/Font'),
               Subtype=NameObject('/Type1'), Name=NameObject('/ZaDb'))
    if case == 'custom font':
        zadb[NameObject('/BaseFont')] = NameObject('/Other')
    dr = obj(Encoding=obj(PDFDocEncoding=encoding),
             Font=obj(Helv=writer._add_object(helv), ZaDb=writer._add_object(zadb)))
    form = obj(Fields=ArrayObject(), DA=TextStringObject('/Helv 0 Tf 0 g '), DR=dr)

    if case == 'field':
        form['/Fields'].append(writer._add_object(obj(FT=NameObject('/Tx'))))
    if case == 'missing fields':
        del form['/Fields']
    if case == 'indirect fields':
        form[NameObject('/Fields')] = writer._add_object(ArrayObject())
    if case == 'extra resources':
        dr[NameObject('/XObject')] = obj()
    if case == 'XFA':
        form[NameObject('/XFA')] = ArrayObject()
    if case == 'signature':
        form[NameObject('/SigFlags')] = NumberObject(1)
    if case == 'appearance':
        form[NameObject('/DA')] = TextStringObject('/Helv 10 Tf 0 g')
    if case == 'orphan widget':
        writer._add_object(obj(Subtype=NameObject('/Widget')))
    if case == 'indirect widget':
        writer._add_object(obj(Subtype=writer._add_object(NameObject('/Widget'))))
    if case == 'orphan field':
        writer._add_object(obj(FT=NameObject('/Tx')))
    if case == 'widget':
        pages[0][NameObject('/Annots')] = ArrayObject([writer._add_object(obj(Subtype=NameObject('/Widget')))])
    if case == 'nested field':
        pages[0][NameObject('/Resources')] = obj(Other=obj(FT=NameObject('/Btn')))
    if case in ('links', 'chained link'):
        action = obj(S=NameObject('/URI'), URI=TextStringObject('https://example.com/'))
        if case == 'chained link':
            action[NameObject('/Next')] = obj(S=NameObject('/GoTo'))
        pages[0][NameObject('/Annots')] = ArrayObject([
            writer._add_object(obj(Subtype=NameObject('/Link'), A=action)) for _ in range(2)])
    if case == 'page actions':
        pages[0][NameObject('/AA')] = obj()
    if case == 'open action':
        writer.root_object[NameObject('/OpenAction')] = obj()
    if case != 'absent':
        writer.root_object[NameObject('/AcroForm')] = form if case == 'direct' else writer._add_object(form)
    output = io.BytesIO()
    writer.write(output)
    return PdfReader(output, strict=True)


class EmptyExportTest(unittest.TestCase):
    def test_empty_export_with_or_without_catalogued_links(self):
        for case in ('empty', 'links'):
            with self.subTest(case=case):
                verify_empty_form(_legacy_form_reader(case))

    def test_unsupported_forms_remain_rejected(self):
        for case in ('absent', 'direct', 'field', 'missing fields', 'indirect fields',
                     'extra resources', 'XFA', 'signature', 'appearance', 'custom font',
                     'custom encoding', 'widget', 'orphan widget', 'nested field',
                     'orphan field', 'indirect widget', 'page actions', 'open action', 'chained link'):
            with self.subTest(case=case), self.assertRaises(ValueError):
                verify_empty_form(_legacy_form_reader(case))


if __name__ == '__main__':
    unittest.main()
