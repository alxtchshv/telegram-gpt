import sys, io, os, resource, textwrap
resource.setrlimit(resource.RLIMIT_CPU, (10,10))
resource.setrlimit(resource.RLIMIT_FSIZE,(24<<20,24<<20))
if sys.platform == 'linux':
    resource.setrlimit(resource.RLIMIT_AS,(520<<20,520<<20))
kind=sys.argv[1]
out=io.BytesIO()
if kind=='ocr':
    import subprocess
    data=sys.stdin.buffer.read()
    languages=subprocess.check_output(['tesseract','--list-langs']).splitlines()
    lang='rus+eng' if b'rus' in languages else 'eng'
    sys.stdout.buffer.write(subprocess.check_output(['tesseract','stdin','stdout','-l',lang],input=data,timeout=10))
    sys.exit(0)
s=sys.stdin.buffer.read().decode()
if kind=='docx':
    from docx import Document
    d=Document()
    for line in s.splitlines():
        if line.startswith('#'):
            d.add_heading(line.lstrip('# '),level=min(3,len(line)-len(line.lstrip('#'))))
        else:
            d.add_paragraph(line)
    d.save(out)
elif kind=='xlsx':
    from openpyxl import Workbook
    from openpyxl.styles import Alignment, Font
    w=Workbook()
    sheet=w.active
    sheet.title='Ответ'
    for i,line in enumerate(s.splitlines(),1):
        for j,value in enumerate(line.strip('|').split('|') if '|' in line else [line],1):
            cell=sheet.cell(i,j)
            cell.value=value.strip()
            cell.data_type='s'
            cell.alignment=Alignment(wrap_text=True,vertical='top')
            cell.font=Font(name='Calibri',size=12,bold=i==1)
            sheet.column_dimensions[cell.column_letter].width=45 if '|' in line else 100
    w.save(out)
elif kind=='pptx':
    from pptx import Presentation
    from pptx.util import Pt
    deck=Presentation()
    lines=textwrap.wrap(s,width=62)
    for i in range(0,len(lines),8):
        slide=deck.slides.add_slide(deck.slide_layouts[1])
        slide.shapes.title.text='Ответ · '+str(i//8+1)
        frame=slide.placeholders[1].text_frame
        frame.text='\n'.join(lines[i:i+8])
        for p in frame.paragraphs:
            p.font.size=Pt(17)
    deck.save(out)
elif kind=='pdf':
    from reportlab.pdfgen.canvas import Canvas
    from reportlab.pdfbase import pdfmetrics
    from reportlab.pdfbase.ttfonts import TTFont
    font=next(p for p in ('/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf','/System/Library/Fonts/Supplemental/Arial.ttf') if os.path.isfile(p))
    pdfmetrics.registerFont(TTFont('Body',font))
    c=Canvas(out,pagesize=(595,842))
    y=790
    for line in s.splitlines():
        for segment in textwrap.wrap(line,width=58) or ['']:
            if y<50:
                c.showPage()
                y=790
            c.setFont('Body',10)
            c.drawString(40,y,segment)
            y-=15
    c.save()
else:
    raise ValueError()
sys.stdout.buffer.write(out.getvalue())
