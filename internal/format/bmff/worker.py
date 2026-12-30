"""Single-use offline codec adapter. All paths are private tmpfs files."""
import json
import os
from pathlib import Path
import resource
import shutil
import subprocess
import sys
import struct

KIND, OP = sys.argv[1:]
SOURCE = "original." + KIND.lower()
RESULT = "result." + KIND.lower()
MAX_FILE = 128 << 20
resource.setrlimit(resource.RLIMIT_FSIZE, (MAX_FILE, MAX_FILE))
os.umask(0o077)


def require(ok, code=10):
    if not ok:
        sys.exit(code)


def run(*args, capture=False, error=11):
    with open("report", "wb") as report:
        proc = subprocess.run(args, stdin=subprocess.DEVNULL,
                              stdout=report if capture else subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, check=False)
    require(proc.returncode == 0, error)
    if capture:
        require(os.stat("report").st_size <= 2 << 20, 13)
        return Path("report").read_bytes()


def metadata(path):
    raw = run("exiftool", "-j", "-G1", "-s", "-a", "-api", "LargeFileSupport=1",
              path, capture=True)
    tags = json.loads(raw)[0]
    require(not any(k.endswith(":Error") for k in tags), 11)
    return {k: str(v) for k, v in tags.items()
            if k.split(":")[0] not in ("SourceFile", "System", "ExifTool", "Composite")}


XMP = {"author": "XMP-dc:Creator", "title": "XMP-dc:Title",
       "description": "XMP-dc:Description", "keywords": "XMP-dc:Subject",
       "comment": "XMP-exif:UserComment"}


def edit(changes, tags):
    require(changes and changes.keys() <= XMP.keys(), 14)
    if all(tags.get(XMP[k], "") == v for k, v in changes.items()):
        return SOURCE
    shutil.copyfile(SOURCE, RESULT)
    run("exiftool", "-overwrite_original",
        *(f"-{XMP[k]}={v}" for k, v in changes.items()), RESULT, error=14)
    updated = metadata(RESULT)
    require(all(updated.get(XMP[k], "") == v for k, v in changes.items()), 14)
    return RESULT


def probe(path):
    raw = run("ffprobe", "-v", "error", "-protocol_whitelist", "file",
              "-f", "mov", "-show_streams", "-show_chapters", "-of", "json", path, capture=True)
    report = json.loads(raw)
    streams = report["streams"]
    require(any(s.get("codec_type") == "video" and s.get("width", 0)>0
                and s.get("height", 0)>0 for s in streams), 11)
    if OP in ("strip", "verify"):
        require(not report.get("chapters"))
    require(len(streams) <= 32, 13)
    return streams


def video(path):
    tracks = probe(path)
    videos = [s for s in tracks if s["codec_type"] == "video"]
    audio = [s for s in tracks if s["codec_type"] == "audio"]
    require(len(videos) == 1 and len(audio) <= 1 and len(tracks) == 1 + len(audio))
    v = videos[0]
    require(v["codec_name"] in ("h264", "hevc", "mpeg4", "mjpeg", "prores"))
    require(v["pix_fmt"] in ("yuv420p", "yuv422p", "yuv444p"))
    require(v["width"] * v["height"] <= 12_000_000 and not v["disposition"]["attached_pic"])
    require(v.get("field_order", "progressive") in ("progressive", "unknown"))
    require(v.get("color_transfer") not in ("smpte2084", "arib-std-b67"))
    require(all(side["side_data_type"] == "Display Matrix" and
                side.get("rotation") in (0, 90, -90, 180, -180)
                for side in v.get("side_data_list", [])))
    if audio:
        a = audio[0]
        require(a["channels"] in (1, 2) and a["codec_name"] in
                ("aac", "alac", "pcm_s16le", "pcm_s16be", "pcm_s24le", "pcm_s24be"))
        require(abs(float(a.get("start_time", 0)) - float(v.get("start_time", 0))) < 0.001)
    require(not v.get("closed_captions") and float(v.get("start_time", 0)) == 0)
    return v, audio[0] if audio else None


def ffmpeg(path):
    return ["ffmpeg", "-v", "error", "-xerror", "-nostdin", "-threads", "1",
            "-filter_threads", "1", "-protocol_whitelist", "file", "-f", "mov", "-i", path]


def timing(path):
    raw = run("ffprobe", "-v", "error", "-protocol_whitelist", "file",
              "-f", "mov", "-select_streams", "v:0", "-show_entries",
              "packet=pts_time", "-of", "csv=p=0", path, capture=True)
    return sorted(float(t.split(b",")[0]) for t in raw.splitlines() if t)


def audio_filter(track):
    rate = int(track["sample_rate"])
    require(8000 <= rate <= 192000)
    samples = round(float(track["duration"]) * rate)
    require(0 < samples <= 2**31)
    return f"atrim=end_sample={samples}"


def digest(path, sound):
    # Compare decoded pixels and audio, independent of packet boundaries.
    args = ["-map", "0:a:0", "-af", audio_filter(sound), "-c:a", "pcm_s24le"] if sound else [
        "-map", "0:v:0", "-fps_mode", "passthrough", "-c:v", "rawvideo", "-threads", "1"]
    return run(*ffmpeg(path), *args, "-f", "hash", "-", capture=True)


def normalize(data, parent=b""):
    # Only operate on the freshly encoded file. FFmpeg writes moov last,
    # so shortening it cannot invalidate sample offsets into mdat.
    out = bytearray()
    for kind, payload in boxes(data):
        if kind == b"udta" and parent == b"moov":
            continue
        if kind in (b"moov", b"trak", b"mdia", b"minf", b"stbl"):
            if kind == b"moov":
                require(len(out)+8+len(payload)==len(data))
            payload = normalize(payload, kind)
        elif kind == b"hdlr":
            require(len(payload)>=24)
            payload = payload[:12] + bytes(13)
        elif kind == b"stsd":
            require(payload[:8]==pack("II",0,1))
            entries = list(boxes(payload[8:]))
            require(len(entries)==1)
            codec, entry = entries[0]
            require(codec in (b"avc1",b"alac") and len(entry)>=16)
            entry = entry[:12]+bytes(4)+entry[16:]
            if codec==b"avc1":
                require(len(entry)>=78)
                entry=entry[:42]+bytes(32)+entry[74:]
            payload=payload[:8]+box(codec,entry)
        out.extend(box(kind,payload))
    return out


def movie():
    v, sound = video(SOURCE)
    args = ["-map", "0:v:0"]
    if sound:
        args += ["-map", "0:a:0", "-af", audio_filter(sound), "-c:a", "alac", "-sample_fmt", "s32p"]
    # Drop frame side data (including captions) before encoding. Remove
    # x264's unregistered encoder-information SEI from the fresh stream.
    run(*ffmpeg(SOURCE), *args, "-map_metadata", "-1", "-map_metadata:s", "-1",
        "-map_chapters", "-1", "-vf", "sidedata=mode=delete", "-fps_mode", "passthrough",
        "-c:v", "libx264", "-threads:v", "1", "-preset", "ultrafast", "-qp", "0",
        "-bsf:v", "filter_units=remove_types=6", "-flags:v", "+bitexact",
        "-fflags", "+bitexact", "-metadata:s:v", "encoder=", "-write_tmcd", "0",
        "-video_track_timescale", "90000", RESULT)
    Path(RESULT).write_bytes(normalize(Path(RESULT).read_bytes()))
    new, new_sound = video(RESULT)
    require(bool(sound) == bool(new_sound), 12)
    for key in ("pix_fmt", "color_space", "color_range", "color_primaries", "color_transfer"):
        require(v.get(key) == new.get(key), 12)
    before, after = timing(SOURCE), timing(RESULT)
    require(before and len(before) == len(after) and
            all(abs(x-y) <= 0.00002 for x,y in zip(before,after)), 12)
    require(abs(float(v["duration"]) - float(new["duration"])) < 0.001, 12)
    if sound:
        require(sound["sample_rate"] == new_sound["sample_rate"] and
                sound["channels"] == new_sound["channels"] and
                audio_filter(sound) == audio_filter(new_sound), 12)
    require(digest(SOURCE, False) == digest(RESULT, False), 12)
    if sound:
        require(digest(SOURCE, sound) == digest(RESULT, new_sound), 12)
    return RESULT


def picture(path, tags):
    info = run("heif-info", path, capture=True)
    require(info.count(b"image:") == 1 and b"alpha channel: yes" not in info)
    require(tags.get("IFD0:Orientation", "Horizontal (normal)") == "Horizontal (normal)")
    require(b"depth channel: yes" not in info)
    require(int(tags["File:ImageWidth"]) * int(tags["File:ImageHeight"]) <= 40_000_000, 13)


def pack(pattern,*values):
    return struct.pack(">"+pattern,*values)

def box(name, data):
    return pack("I4s",8+len(data),name)+data

def heic(raw, width,height, color=b""):
    # Only called on the output of our own single-frame encoder.
    stsd = raw
    for name in (b"moov", b"trak", b"mdia", b"minf", b"stbl", b"stsd"):
        stsd = child(stsd, name)
    entry = child(stsd[8:], b"hvc1")
    config = box(b"hvcC", child(entry[78:], b"hvcC"))
    sample = child(raw, b"mdat")
    brand=box(b"ftyp",b"heic"+bytes(4)+b"mif1heic")
    handler=box(b"hdlr",bytes(8)+b"pict"+bytes(13))
    primary=box(b"pitm",pack("IH",0,1))
    location=box(b"iloc",pack("IBBHHHHII",0,0x44,0,1,1,0,1,len(brand)+8,len(sample)))
    info=box(b"iinf",pack("IH",0,1)+box(b"infe",pack("IHH",2<<24,1,0)+b"hvc1"+bytes(1)))
    size=box(b"ispe",pack("III",0,width,height))
    pixels=box(b"pixi",bytes(4)+bytes([3,8,8,8]))
    props=box(b"ipco",config+size+pixels+color)
    refs=bytes([129,2,3])+(b"\x04" if color else b"")
    assoc=box(b"ipma",pack("IIHB",0,1,1,len(refs))+refs)
    meta=box(b"meta",bytes(4)+handler+primary+location+info+box(b"iprp",props+assoc))
    return brand+box(b"mdat",sample)+meta



def boxes(buf):
    pos = 0
    while pos < len(buf):
        require(pos + 8 <= len(buf), 11)
        n, kind = struct.unpack_from(">I4s", buf, pos)
        header = 8
        if n == 1:
            require(pos+16 <= len(buf), 11)
            n = struct.unpack_from(">Q", buf, pos+8)[0]
            header = 16
        elif n == 0:
            n = len(buf)-pos
        require(header <= n <= len(buf)-pos, 11)
        yield kind, buf[pos+header:pos+n]
        pos += n


def child(buf, name):
    found = [payload for kind, payload in boxes(buf) if kind == name]
    require(len(found) == 1)
    return found[0]


def primary(data, meta):
    # Only single-extent, self-contained HEVC samples. Never follow a
    # data-reference URL or an offset outside the media-data box.
    pitm = child(meta, b"pitm")
    loc = child(meta, b"iloc")
    require(len(pitm) == 6 and len(loc) >= 8 and loc[0] in (0, 1))
    target = int.from_bytes(pitm[4:], "big")
    offset, length, base = loc[4] >> 4, loc[4] & 15, loc[5] >> 4
    require(loc[5] & 15 == 0 and max(offset,length,base) <= 8)
    pos = 6

    def read(n):
        nonlocal pos
        require(pos+n <= len(loc), 11)
        pos += n
        return int.from_bytes(loc[pos-n:pos], "big")

    found = None
    for _ in range(read(2)):
        item = read(2)
        if loc[0]:
            require(read(2) == 0)
        require(read(2) == 0)
        start = read(base)
        require(read(2) == 1)
        start += read(offset)
        n = read(length)
        if item == target:
            require(n > 0 and start+n <= len(data), 11)
            cursor = 0
            for kind, payload in boxes(data):
                header = 16 if data[cursor:cursor+4] == bytes([0,0,0,1]) else 8
                if kind == b"mdat" and cursor+header <= start and start+n <= cursor+header+len(payload):
                    require(found is None, 11)
                    found = data[start:start+n]
                    break
                cursor += len(payload)+header
            require(found is not None, 11)
    require(pos == len(loc) and found is not None, 11)
    return found


def annex_b(config, sample):
    require(len(config) >= 23 and config[0] == 1 and config[21] & 3 == 3)
    out = bytearray()

    def unit(buf, pos, size):
        require(pos+size <= len(buf), 11)
        n = int.from_bytes(buf[pos:pos+size], "big")
        pos += size
        require(2 <= n <= len(buf)-pos, 11)
        out.extend(bytes([0,0,0,1]))
        out.extend(buf[pos:pos+n])
        return pos+n

    pos = 23
    for _ in range(config[22]):
        require(pos+3 <= len(config), 11)
        count = int.from_bytes(config[pos+1:pos+3], "big")
        pos += 3
        for _ in range(count):
            pos = unit(config, pos, 2)
    require(pos == len(config), 11)
    pos = 0
    while pos < len(sample):
        pos = unit(sample, pos, 4)
    return out


def properties(meta):
    pitm = child(meta,b"pitm")
    require(len(pitm)==6 and pitm[:4]==bytes(4))
    item = pitm[4:]
    iinf = child(meta,b"iinf")
    require(iinf[:4]==bytes(4))
    entries = [v for k,v in boxes(iinf[6:]) if k==b"infe" and v[4:6]==item]
    require(len(entries)==1 and entries[0][:4]==bytes([2,0,0,0]) and entries[0][6:8]==bytes(2))
    kind = entries[0][8:12]
    require(kind in (b"hvc1", b"grid"))
    iprp = child(meta,b"iprp")
    table = list(boxes(child(iprp,b"ipco")))
    ipma = child(iprp,b"ipma")
    require(len(ipma)>=8 and ipma[:4]==bytes(4))
    pos = 8
    props = {}
    for _ in range(int.from_bytes(ipma[4:8],"big")):
        require(pos+3 <= len(ipma),11)
        key, count = ipma[pos:pos+2], ipma[pos+2]
        pos += 3
        require(pos+count <= len(ipma),11)
        if key==item:
            require(not props)
            for entry in ipma[pos:pos+count]:
                index = entry & 127
                require(0<index<=len(table),11)
                name, val = table[index-1]
                require(name not in props)
                props[name]=val
        pos += count
    require(pos==len(ipma) and b"ispe" in props)
    require(set(props) <= {b"ispe",b"pixi",b"hvcC",b"colr",b"irot",b"imir",b"clap",b"clli"})
    return kind,props


def planes(path, dst):
    data = Path(path).read_bytes()
    meta = child(data,b"meta")[4:]
    kind,props = properties(meta)
    color = b""
    if b"colr" in props:
        colr = props[b"colr"]
        if colr.startswith(b"nclx"):
            require(len(colr)==11 and colr[10] in (0,128))
            prim,transfer,matrix = struct.unpack(">HHH",colr[4:10])
            require(prim in (1,2,9,12) and transfer in (1,2,6,13) and matrix in (1,2,5,6,9))
            color=box(b"colr",colr)
        else:
            require(colr[:4] in (b"prof",b"rICC") and PROFILE is not None)
            if PROFILE:
                color=box(b"colr",b"prof"+PROFILE)
    if kind==b"grid" or any(k in props for k in (b"irot",b"imir",b"clap")):
        require(path==SOURCE)
        require(props.get(b"pixi", b"")[4:]==bytes([3,8,8,8]))
        run("heif-convert",path,"tiles.y4m")
        with open("tiles.y4m","rb") as f:
            header=f.readline(128).split()
            require(header[0]==b"YUV4MPEG2" and f.readline(64)==b"FRAME\n")
            w,h=int(header[1][1:]),int(header[2][1:])
            require(16<=w<=16384 and 16<=h<=16384 and w*h<=40_000_000 and not (w%2 or h%2))
            pixels=f.read(w*h*3//2+1)
            require(len(pixels)==w*h*3//2)
            Path(dst).write_bytes(pixels)
        return w,h,"pc",color
    config = props[b"hvcC"]
    sample = primary(data,meta)
    Path("frame.hevc").write_bytes(annex_b(config,sample))
    info = json.loads(run("ffprobe","-v","error","-f","hevc","-show_streams",
                          "-of","json","frame.hevc",capture=True))["streams"][0]
    w,h = info["width"],info["height"]
    require(16<=w<=16384 and 16<=h<=16384 and w*h<=40_000_000 and not (w%2 or h%2))
    require(info["pix_fmt"] in ("yuv420p","yuvj420p"))
    require(info.get("color_transfer","unknown") in ("unknown","bt709","iec61966-2-1"))
    run("ffmpeg","-v","error","-xerror","-threads","1","-f","hevc","-i","frame.hevc",
        "-threads","1","-f","rawvideo","-y",dst)
    require(os.stat(dst).st_size == w*h*3//2,11)
    require(props[b"ispe"]==pack("III",0,w,h))
    return w,h,info.get("color_range","tv"),color


def photo(tags):
    picture(SOURCE, tags)
    w,h,rng,color = planes(SOURCE,"source.raw")
    mode = "full" if rng=="pc" else "limited"
    params = "lossless=1:info=0:pools=none:frame-threads=1:log-level=error:keyint=1:range="+mode
    run("ffmpeg","-v","error","-f","rawvideo","-pix_fmt","yuv420p","-s",f"{w}x{h}",
        "-i","source.raw","-frames:v","1","-c:v","libx265","-preset","ultrafast",
        "-x265-params",params,"-tag:v","hvc1","-fflags","+bitexact","frame.mp4")
    Path(RESULT).write_bytes(heic(Path("frame.mp4").read_bytes(),w,h,color))
    require(planes(RESULT,"check.raw") == (w,h,rng,color),12)
    require(Path("source.raw").read_bytes()==Path("check.raw").read_bytes(),12)
    return RESULT


def main():
    global PROFILE
    import base64
    changes, profile = json.loads(sys.stdin.buffer.readline(65536))
    PROFILE = base64.b64decode(profile) if profile is not None else None
    with open(SOURCE, "wb") as f:
        shutil.copyfileobj(sys.stdin.buffer, f)
    tags = metadata(SOURCE)
    if KIND == "HEIC":
        require(tags.get("File:FileType") in ("HEIC", "HEIF"))
    else:
        require(tags.get("File:FileType") in ("MOV", "MP4", "M4V"))
    if OP == "inspect":
        if KIND == "HEIC":
            run("heif-info", SOURCE)
        else:
            probe(SOURCE)
        require(len(tags) <= 256, 13)
        print(json.dumps([dict(name=k, value=v) for k, v in sorted(tags.items())]))
        return
    if OP == "set":
        output = edit(changes, tags)
    elif KIND == "HEIC":
        output = photo(tags)
    else:
        output = movie()
    with open(output, "rb") as f:
        shutil.copyfileobj(f, sys.stdout.buffer)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, ValueError, OSError, TypeError):
        sys.exit(11)
