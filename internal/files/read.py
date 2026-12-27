import sys, io, re, zipfile, resource, xml.etree.ElementTree as ET
resource.setrlimit(resource.RLIMIT_CPU, (8, 8))
resource.setrlimit(resource.RLIMIT_FSIZE, (32<<20, 32<<20))
if sys.platform == 'linux':
    resource.setrlimit(resource.RLIMIT_AS, (400<<20,400<<20))
kind=sys.argv[1]
data=sys.stdin.buffer.read((20<<20)+1)
if len(data)>20<<20:
    raise ValueError()
if kind=='.heic':
    import subprocess
    with open("input.heic","wb") as f:
        f.write(data)
    subprocess.run(["heif-convert","input.heic","out.jpg"],check=True,stdout=subprocess.DEVNULL,timeout=10)
    with open("out.jpg","rb") as f:
        sys.stdout.buffer.write(f.read(20<<20))
    sys.exit(0)
if kind not in ('.docx','.pptx','.xlsx'):
    if b'\x00' in data or len(data)>180000:
        raise ValueError()
    print(data.decode('utf-8-sig'))
    sys.exit(0)
patterns={'.docx':r'word/document.xml','.pptx':r'ppt/slides/slide[0-9]+\.xml','.xlsx':r'xl/(sharedStrings|worksheets/sheet[0-9]+)\.xml'}
with zipfile.ZipFile(io.BytesIO(data)) as z:
    if len(z.infolist())>3000 or sum(x.file_size for x in z.infolist())>48<<20:
        raise ValueError()
    shared=[]
    for name in sorted(z.namelist(),key=lambda x:(len(x),x)):
        if not re.fullmatch(patterns[kind],name):
            continue
        xml=z.read(name)
        if b'<!' in xml or b'\x00' in xml or len(xml)>8<<20:
            raise ValueError()
        root=ET.fromstring(xml)
        if name=='xl/sharedStrings.xml':
            shared=[''.join(el.itertext()) for el in root]
        elif kind=='.xlsx':
            print(name)
            for cell in root.findall('.//{*}c'):
                val=cell.findtext('{*}v') or cell.findtext('{*}is/{*}t') or ''
                if cell.get('t')=='s':
                    val=shared[int(val)]
                print(cell.get('r'),val)
        else:
            for p in root.findall('.//{*}p'):
                print(''.join(t.text or '' for t in p.findall('.//{*}t')))
