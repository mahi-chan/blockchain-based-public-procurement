"""Build ProcureChain-BD_Report.docx from sections/*.md.

Run: ~/.venvs/procurechain/bin/python build_docx.py
Citations are written as {key} in the sections; keys are numbered [n] in order of
first appearance, and references.md (lines "key: IEEE text") becomes the list.
"""
import re
import sys
from pathlib import Path

import pypandoc
from docx import Document
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.shared import Cm, Pt

HERE = Path(__file__).parent
OUT = HERE / "ProcureChain-BD_Report.docx"
BODY_FONT = "Times New Roman"


def load_refs():
    refs = {}
    for line in (HERE / "references.md").read_text().splitlines():
        m = re.match(r"^([a-z0-9]+):\s*(.+)$", line.strip())
        if m:
            refs[m.group(1)] = m.group(2)
    return refs


def number_citations(text, refs):
    order = []

    def repl(m):
        nums = []
        for key in re.findall(r"\{([a-z0-9]+)\}", m.group(0)):
            if key not in refs:
                sys.exit(f"unknown citation key: {key}")
            if key not in order:
                order.append(key)
            nums.append(order.index(key) + 1)
        return "[" + ", ".join(str(n) for n in nums) + "]"

    text = re.sub(r"(?:\{[a-z0-9]+\})+", repl, text)
    unused = sorted(set(refs) - set(order))
    if unused:
        print("warning: unused references:", ", ".join(unused))
    ref_md = "\n".join(f"{i}. {refs[k]}" for i, k in enumerate(order, 1))
    return text, ref_md


def assemble():
    refs = load_refs()
    parts = [p.read_text() for p in sorted((HERE / "sections").glob("*.md"))]
    body = "\n\n".join(parts)
    body, ref_md = number_citations(body, refs)
    body += "\n\n# References {-}\n\n" + ref_md + "\n"
    return body


def make_reference_docx(path):
    """Pandoc's default reference.docx with fonts and sizes adjusted."""
    pypandoc.convert_text("x", "docx", format="md", outputfile=str(path))
    doc = Document(str(path))
    sizes = {"Normal": 12, "Body Text": 12, "First Paragraph": 12, "Compact": 12,
             "Title": 20, "Subtitle": 14, "Heading 1": 14, "Heading 2": 12,
             "Heading 3": 12, "Caption": 10, "Image Caption": 10, "Table Caption": 10,
             "Source Code": 9}
    for name, size in sizes.items():
        try:
            st = doc.styles[name]
        except KeyError:
            continue
        st.font.name = "Courier New" if name == "Source Code" else BODY_FONT
        rpr = st.element.get_or_add_rPr()
        rfonts = rpr.find(qn("w:rFonts"))
        if rfonts is None:
            rfonts = OxmlElement("w:rFonts")
            rpr.append(rfonts)
        for attr in ("w:ascii", "w:hAnsi", "w:cs", "w:eastAsia"):
            rfonts.set(qn(attr), st.font.name)
        for attr in ("w:asciiTheme", "w:hAnsiTheme", "w:cstheme", "w:eastAsiaTheme"):
            rfonts.attrib.pop(qn(attr), None)
        st.font.size = Pt(size)
        if name.startswith("Heading") or name == "Title":
            st.font.bold = True
            st.font.color.rgb = None
        pf = st.paragraph_format
        if name in ("Body Text", "First Paragraph", "Normal"):
            pf.line_spacing = 1.15
            pf.space_after = Pt(6)
            pf.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
        if name.startswith("Heading"):
            pf.space_before = Pt(10)
            pf.space_after = Pt(4)
    doc.save(str(path))


def add_page_number(section):
    p = section.footer.paragraphs[0]
    p.alignment = WD_ALIGN_PARAGRAPH.CENTER
    run = p.add_run()
    for kind, text in (("begin", None), (None, "PAGE"), ("end", None)):
        if kind:
            el = OxmlElement("w:fldChar")
            el.set(qn("w:fldCharType"), kind)
        else:
            el = OxmlElement("w:instrText")
            el.set(qn("xml:space"), "preserve")
            el.text = text
        run._r.append(el)


def set_cell_borders(table):
    tbl_pr = table._tbl.tblPr
    borders = OxmlElement("w:tblBorders")
    for edge in ("top", "left", "bottom", "right", "insideH", "insideV"):
        el = OxmlElement(f"w:{edge}")
        el.set(qn("w:val"), "single")
        el.set(qn("w:sz"), "4")
        el.set(qn("w:color"), "808080")
        borders.append(el)
    tbl_pr.append(borders)


def post_process(path):
    doc = Document(str(path))
    for s in doc.sections:
        s.page_height, s.page_width = Cm(29.7), Cm(21.0)
        s.left_margin = s.right_margin = Cm(2.2)
        s.top_margin = s.bottom_margin = Cm(2.2)
        add_page_number(s)
    for t in doc.tables:
        t.alignment = WD_TABLE_ALIGNMENT.CENTER
        set_cell_borders(t)
        for i, row in enumerate(t.rows):
            for cell in row.cells:
                for p in cell.paragraphs:
                    p.paragraph_format.space_after = Pt(0)
                    p.paragraph_format.line_spacing = 1.0
                    p.alignment = WD_ALIGN_PARAGRAPH.LEFT
                    for r in p.runs:
                        r.font.size = Pt(9.5)
                        r.font.name = BODY_FONT
                        if i == 0:
                            r.font.bold = True
            if i == 0:
                for cell in row.cells:
                    shd = OxmlElement("w:shd")
                    shd.set(qn("w:val"), "clear")
                    shd.set(qn("w:fill"), "E7EEF6")
                    cell._tc.get_or_add_tcPr().append(shd)
    in_refs = False
    for p in doc.paragraphs:
        if p.style.name.startswith("Heading") :
            in_refs = p.text.strip() == "References"
            continue
        if in_refs:
            p.paragraph_format.space_after = Pt(2)
            p.paragraph_format.line_spacing = 1.0
            for r in p.runs:
                r.font.size = Pt(10)
    doc.save(str(path))


def main():
    md = assemble()
    (HERE / "build").mkdir(exist_ok=True)
    (HERE / "build" / "report.md").write_text(md)
    ref = HERE / "build" / "reference.docx"
    make_reference_docx(ref)
    pypandoc.convert_text(
        md, "docx", format="markdown", outputfile=str(OUT),
        extra_args=["--number-sections", f"--reference-doc={ref}",
                    f"--resource-path={HERE}", "--toc", "--toc-depth=1",
                    "--metadata=toc-title:Contents"],
    )
    post_process(OUT)
    words = len(re.sub(r"!\[.*?\]\(.*?\)", "", md).split())
    print(f"built {OUT.name}; ~{words} words of source")


if __name__ == "__main__":
    main()
