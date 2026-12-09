#!/usr/bin/env python3
import json
import os
import shutil
import subprocess
import sys
import zipfile
from pathlib import Path


def split_pdf(input_pdf: str, out_dir: str, base_name: str, max_bytes: int) -> list[str]:
    from pypdf import PdfReader, PdfWriter

    os.makedirs(out_dir, exist_ok=True)
    src_size = os.path.getsize(input_pdf)
    if src_size <= max_bytes:
        dest = os.path.join(out_dir, f"{base_name}.pdf")
        if os.path.abspath(input_pdf) != os.path.abspath(dest):
            shutil.copy2(input_pdf, dest)
        return [dest]

    reader = PdfReader(input_pdf)
    total_pages = len(reader.pages)
    if total_pages == 0:
        raise RuntimeError("Empty PDF")

    temp_parts: list[str] = []
    start = 0
    # Average pages per chunk heuristic to reduce re-writes
    avg_page_bytes = max(src_size / total_pages, 1024)
    est_pages_per_chunk = max(1, int((max_bytes * 0.85) / avg_page_bytes))

    while start < total_pages:
        lo = start + 1
        hi = min(total_pages, max(start + 1, start + est_pages_per_chunk * 2))
        # Expand upper bound if guess was too conservative
        best_end = lo
        probe = min(total_pages, start + est_pages_per_chunk)

        def write_range(s: int, e: int, path: str) -> int:
            w = PdfWriter()
            for idx in range(s, e):
                w.add_page(reader.pages[idx])
            with open(path, "wb") as f:
                w.write(f)
            return os.path.getsize(path)

        tmp_probe = os.path.join(out_dir, f"_probe_{start}.pdf")
        sz = write_range(start, probe, tmp_probe)
        if sz <= max_bytes:
            best_end = probe
            while probe < total_pages:
                nxt = min(total_pages, probe + max(1, (probe - start) // 2))
                sz2 = write_range(start, nxt, tmp_probe)
                if sz2 <= max_bytes:
                    best_end = nxt
                    probe = nxt
                else:
                    hi = nxt - 1
                    lo = best_end
                    break
            else:
                lo = best_end + 1
                hi = best_end
        else:
            hi = probe - 1

        # Binary search exact largest [start, best_end) <= max_bytes
        while lo <= hi:
            mid = (lo + hi) // 2
            if mid <= start:
                break
            szm = write_range(start, mid, tmp_probe)
            if szm <= max_bytes:
                best_end = mid
                lo = mid + 1
            else:
                hi = mid - 1

        final_part = os.path.join(out_dir, f"_chunk_{len(temp_parts)+1}.pdf")
        sz_final = write_range(start, best_end, final_part)
        if os.path.exists(tmp_probe):
            os.remove(tmp_probe)

        if sz_final > max_bytes and best_end == start + 1:
            # Single giant page: re-render compressed JPEG page to fit <= max_bytes
            import fitz

            doc = fitz.open(input_pdf)
            out_doc = fitz.open()
            pix = doc[start].get_pixmap(dpi=120)
            new_p = out_doc.new_page(width=doc[start].rect.width, height=doc[start].rect.height)
            new_p.insert_image(new_p.rect, stream=pix.tobytes("jpeg", jpg_quality=75))
            out_doc.save(final_part, deflate=True, garbage=4)

        temp_parts.append(final_part)
        start = best_end

    total_parts = len(temp_parts)
    named_parts: list[str] = []
    for i, tp in enumerate(temp_parts, 1):
        dest = os.path.join(out_dir, f"{base_name}_Part{i}_of_{total_parts}.pdf")
        shutil.move(tp, dest)
        named_parts.append(dest)
    return named_parts


def run_libreoffice(input_path: str, out_fmt: str, out_dir: str) -> str:
    cmd = [
        "libreoffice",
        "--headless",
        "--norestore",
        "--convert-to",
        out_fmt,
        "--outdir",
        out_dir,
        input_path,
    ]
    res = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=180)
    if res.returncode != 0:
        raise RuntimeError(f"LibreOffice error: {res.stderr.decode(errors='ignore')[:300]}")
    stem = Path(input_path).stem
    for p in Path(out_dir).iterdir():
        if p.stem == stem and p.suffix.lower().lstrip(".") == out_fmt.lower():
            return str(p)
    raise RuntimeError("Converted output not found")


def normalize_target(target: str) -> str:
    t = target.strip().lower().lstrip(".")
    aliases = {
        "word": "docx",
        "ورد": "docx",
        "وورد": "docx",
        "doc": "docx",
        "docx": "docx",
        "ppt": "pptx",
        "pptx": "pptx",
        "بوربوينت": "pptx",
        "باوربوينت": "pptx",
        "عرض": "pptx",
        "pdf": "pdf",
        "بي دي اف": "pdf",
        "xlsx": "xlsx",
        "excel": "xlsx",
        "اكسل": "xlsx",
        "إكسل": "xlsx",
        "images": "images",
        "img": "images",
        "png": "images",
        "صور": "images",
        "canva": "canva",
        "كانفا": "canva",
        "compress": "compress",
        "ضغط": "compress",
    }
    return aliases.get(t, t)


def convert_document(input_path: str, target_raw: str, out_dir: str) -> list[str]:
    os.makedirs(out_dir, exist_ok=True)
    target = normalize_target(target_raw)
    ext = Path(input_path).suffix.lower().lstrip(".")
    stem = Path(input_path).stem

    if target == "canva":
        # Canva exports (PDF/PPTX/PNG) -> editable PPTX; Word/Excel -> Canva-ready PPTX
        target = "pptx" if ext != "pptx" else "docx"

    if target == "compress" and ext == "pdf":
        import fitz

        doc = fitz.open(input_path)
        out_doc = fitz.open()
        for page in doc:
            pix = page.get_pixmap(dpi=115)
            np = out_doc.new_page(width=page.rect.width, height=page.rect.height)
            np.insert_image(np.rect, stream=pix.tobytes("jpeg", jpg_quality=70))
        out_pdf = os.path.join(out_dir, f"{stem}_compressed.pdf")
        out_doc.save(out_pdf, deflate=True, garbage=4)
        return [out_pdf]

    # Image -> PDF / DOCX / PPTX
    if ext in {"png", "jpg", "jpeg", "webp", "bmp", "tiff"}:
        from PIL import Image

        im = Image.open(input_path).convert("RGB")
        if target == "pdf":
            out_pdf = os.path.join(out_dir, f"{stem}.pdf")
            im.save(out_pdf, "PDF", resolution=150.0)
            return [out_pdf]
        if target == "docx":
            from docx import Document
            from docx.shared import Inches

            doc = Document()
            png_tmp = os.path.join(out_dir, "_img.png")
            im.save(png_tmp, "PNG")
            doc.add_picture(png_tmp, width=Inches(6.2))
            out_docx = os.path.join(out_dir, f"{stem}.docx")
            doc.save(out_docx)
            return [out_docx]
        if target == "pptx":
            from pptx import Presentation
            from pptx.util import Inches

            prs = Presentation()
            prs.slide_width = Inches(13.333)
            prs.slide_height = Inches(7.5)
            slide = prs.slides.add_slide(prs.slide_layouts[6])
            png_tmp = os.path.join(out_dir, "_img.png")
            im.save(png_tmp, "PNG")
            slide.shapes.add_picture(png_tmp, Inches(0.5), Inches(0.4), height=Inches(6.7))
            out_pptx = os.path.join(out_dir, f"{stem}.pptx")
            prs.save(out_pptx)
            return [out_pptx]

    # Word (DOCX/DOC/RTF/ODT) -> PDF / PPTX / Images / XLSX
    if ext in {"docx", "doc", "rtf", "odt"}:
        if target == "pdf":
            return [run_libreoffice(input_path, "pdf", out_dir)]
        if target == "pptx":
            src_docx = input_path
            if ext != "docx":
                src_docx = run_libreoffice(input_path, "docx", out_dir)
            from docx import Document
            from pptx import Presentation
            from pptx.util import Inches, Pt

            d = Document(src_docx)
            prs = Presentation()
            prs.slide_width = Inches(13.333)
            prs.slide_height = Inches(7.5)

            sections: list[tuple[str, list[str]]] = []
            cur_title = stem
            cur_lines: list[str] = []
            for p in d.paragraphs:
                txt = p.text.strip()
                if not txt:
                    continue
                style_name = (p.style.name or "").lower()
                if "heading" in style_name or "title" in style_name:
                    if cur_lines:
                        sections.append((cur_title, cur_lines))
                    cur_title = txt[:90]
                    cur_lines = []
                else:
                    cur_lines.append(txt)
                    if len(cur_lines) >= 7:
                        sections.append((cur_title, cur_lines))
                        cur_lines = []
            if cur_lines or not sections:
                sections.append((cur_title, cur_lines or ["(محتوى المستند)"]))

            for title, body_lines in sections[:60]:
                slide = prs.slides.add_slide(prs.slide_layouts[1])
                slide.shapes.title.text = title
                tf = slide.placeholders[1].text_frame
                tf.clear()
                for idx, line in enumerate(body_lines):
                    para = tf.paragraphs[0] if idx == 0 else tf.add_paragraph()
                    para.text = line
                    para.font.size = Pt(18)
            out_pptx = os.path.join(out_dir, f"{stem}.pptx")
            prs.save(out_pptx)
            return [out_pptx]
        if target == "images":
            pdf_p = run_libreoffice(input_path, "pdf", out_dir)
            return convert_document(pdf_p, "images", out_dir)
        if target == "xlsx":
            src_docx = input_path if ext == "docx" else run_libreoffice(input_path, "docx", out_dir)
            from docx import Document
            import openpyxl

            d = Document(src_docx)
            wb = openpyxl.Workbook()
            ws = wb.active
            ws.title = "Document"
            for tbl in d.tables:
                for row in tbl.rows:
                    ws.append([c.text.strip() for c in row.cells])
                ws.append([])
            for p in d.paragraphs:
                if p.text.strip():
                    ws.append([p.text.strip()])
            out_xlsx = os.path.join(out_dir, f"{stem}.xlsx")
            wb.save(out_xlsx)
            return [out_xlsx]

    # PowerPoint (PPTX/PPT/ODP) -> PDF / DOCX / Images
    if ext in {"pptx", "ppt", "odp"}:
        if target == "pdf":
            return [run_libreoffice(input_path, "pdf", out_dir)]
        if target == "images":
            pdf_p = run_libreoffice(input_path, "pdf", out_dir)
            return convert_document(pdf_p, "images", out_dir)
        if target == "docx":
            src_pptx = input_path if ext == "pptx" else run_libreoffice(input_path, "pptx", out_dir)
            from docx import Document
            from pptx import Presentation

            prs = Presentation(src_pptx)
            doc = Document()
            for idx, slide in enumerate(prs.slides, 1):
                title = slide.shapes.title.text.strip() if slide.shapes.title else f"Slide {idx}"
                doc.add_heading(title or f"Slide {idx}", level=1)
                for shape in slide.shapes:
                    if shape.has_text_frame:
                        for para in shape.text_frame.paragraphs:
                            t = para.text.strip()
                            if t and t != title:
                                doc.add_paragraph(t)
                if slide.has_notes_slide and slide.notes_slide.notes_text_frame:
                    nt = slide.notes_slide.notes_text_frame.text.strip()
                    if nt:
                        doc.add_paragraph(f"[ملاحظات]: {nt}")
            out_docx = os.path.join(out_dir, f"{stem}.docx")
            doc.save(out_docx)
            return [out_docx]

    # Excel / CSV -> PDF / DOCX / PPTX
    if ext in {"xlsx", "xls", "csv", "ods"}:
        if target == "pdf":
            return [run_libreoffice(input_path, "pdf", out_dir)]
        if target == "docx":
            pdf_p = run_libreoffice(input_path, "pdf", out_dir)
            return convert_document(pdf_p, "docx", out_dir)
        if target == "pptx":
            pdf_p = run_libreoffice(input_path, "pdf", out_dir)
            return convert_document(pdf_p, "pptx", out_dir)

    # TXT / HTML / MD -> PDF / DOCX / PPTX
    if ext in {"txt", "md", "html", "htm"}:
        if target == "pdf":
            return [run_libreoffice(input_path, "pdf", out_dir)]
        if target == "docx":
            return [run_libreoffice(input_path, "docx", out_dir)]
        if target == "pptx":
            docx_p = run_libreoffice(input_path, "docx", out_dir)
            return convert_document(docx_p, "pptx", out_dir)

    # PDF -> Word (DOCX) / PowerPoint (PPTX) / Excel (XLSX) / Images (ZIP)
    if ext == "pdf":
        if target == "docx":
            from pdf2docx import Converter

            out_docx = os.path.join(out_dir, f"{stem}.docx")
            cv = Converter(input_path)
            try:
                cv.convert(out_docx)
            finally:
                cv.close()
            return [out_docx]

        if target == "pptx":
            import fitz
            from pptx import Presentation
            from pptx.util import Inches

            doc = fitz.open(input_path)
            prs = Presentation()
            prs.slide_width = Inches(13.333)
            prs.slide_height = Inches(7.5)
            blank = prs.slide_layouts[6]
            for i, page in enumerate(doc):
                if i >= 120:
                    break
                pix = page.get_pixmap(dpi=160)
                img_p = os.path.join(out_dir, f"_slide_{i}.png")
                pix.save(img_p)
                slide = prs.slides.add_slide(blank)
                w, h = pix.width, pix.height
                ratio = min(13.333 / w, 7.5 / h)
                sw, sh = w * ratio, h * ratio
                left = (13.333 - sw) / 2.0
                top = (7.5 - sh) / 2.0
                slide.shapes.add_picture(img_p, Inches(left), Inches(top), width=Inches(sw), height=Inches(sh))
            out_pptx = os.path.join(out_dir, f"{stem}.pptx")
            prs.save(out_pptx)
            return [out_pptx]

        if target == "xlsx":
            import fitz
            import openpyxl

            doc = fitz.open(input_path)
            wb = openpyxl.Workbook()
            ws = wb.active
            ws.title = "PDF_Extract"
            for i, page in enumerate(doc, 1):
                ws.append([f"--- Page {i} ---"])
                for line in page.get_text("text").splitlines():
                    if line.strip():
                        cols = [c.strip() for c in line.split("  ") if c.strip()]
                        ws.append(cols if cols else [line.strip()])
            out_xlsx = os.path.join(out_dir, f"{stem}.xlsx")
            wb.save(out_xlsx)
            return [out_xlsx]

        if target == "images":
            import fitz

            doc = fitz.open(input_path)
            out_zip = os.path.join(out_dir, f"{stem}_pages.zip")
            with zipfile.ZipFile(out_zip, "w", zipfile.ZIP_DEFLATED) as zf:
                for i, page in enumerate(doc, 1):
                    if i > 100:
                        break
                    pix = page.get_pixmap(dpi=150)
                    img_p = os.path.join(out_dir, f"page_{i:03d}.png")
                    pix.save(img_p)
                    zf.write(img_p, arcname=f"page_{i:03d}.png")
            return [out_zip]

    raise RuntimeError(f"Unsupported conversion: .{ext} -> {target}")


if __name__ == "__main__":
    mode = sys.argv[1]
    if mode == "split_pdf":
        parts = split_pdf(sys.argv[2], sys.argv[3], sys.argv[4], int(sys.argv[5]))
        print(json.dumps({"parts": parts}))
    elif mode == "convert":
        outputs = convert_document(sys.argv[2], sys.argv[3], sys.argv[4])
        print(json.dumps({"outputs": outputs}))
    else:
        raise SystemExit(f"Unknown mode: {mode}")
