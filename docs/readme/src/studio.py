# /// script
# requires-python = "==3.13.*"
# dependencies = ["bpy==5.3.1"]
# ///
"""The photo studio of the website and the README: the mark and the machines as objects, rendered with Blender.

Run: uv run docs/readme/src/studio.py all            every picture, into site/assets/shots (about an hour with a good GPU, needs ffmpeg)
     uv run docs/readme/src/studio.py VIEW THEME LANG LIT OUT.png|avif [SAMPLES] [WIDTH]

VIEW   wide, tall      the first screen, for a desktop and for a phone
       hub, hub-tall   the four parts of Alex, seen from above
       orb, lamp       close-ups
       mac mini pc old cloud tower   one machine alone
THEME  dark (night) or light (day)
LIT    what has the job: mac, mini, pc, old, cloud, tower, orb, or none. For one machine alone also off.

Next to a PNG goes OUT.json: where the things are in it, as shares of its width and height.
What the laptops show is in screens/, made by screens/desk.mjs.
"""

import json
import math
import os
import subprocess
import sys
import tempfile
from pathlib import Path

import bpy  # first: it brings the other two
import bmesh
from bpy_extras.object_utils import world_to_camera_view
from mathutils import Vector

HERE = Path(__file__).resolve().parent
ALONE = ("mac", "mini", "pc", "old", "cloud", "tower")


def every(only: list[str]) -> None:
    """One process for each picture. What is there already is left alone, so it can be stopped and run again, also twice side by side."""
    out = HERE.parents[2] / "site/assets/shots"
    out.mkdir(exist_ok=True)
    jobs = [(v, lang, lit) for v in ("wide", "tall") for lang in ("zh", "en") for lit in ("none", "mini", "mac", "old", "orb")]
    jobs += [(v, lang, "none") for v in ("hub", "hub-tall") for lang in ("zh", "en")] + [("orb", "", "orb"), ("lamp", "", "mini")]
    jobs += [(v, lang, lit) for v in ALONE for lang in (("zh", "en") if v == "mac" else ("",)) for lit in ("off", "none", v)]
    for view, lang, lit in jobs:
        for mode in ("dark", "light"):
            path = out / ("-".join(filter(None, (view, mode, lang, lit))) + ".avif")
            if only and view not in only or path.exists():
                continue
            busy = Path(tempfile.gettempdir()) / (path.name + ".busy")
            try:
                os.close(os.open(busy, os.O_CREAT | os.O_EXCL))
            except FileExistsError:
                continue
            try:
                print(path.name, flush=True)
                subprocess.run([sys.executable, __file__, view, mode, lang or "zh", lit, path], check=True, stdout=subprocess.DEVNULL)
            finally:
                busy.unlink()


if sys.argv[1:2] == ["all"]:
    sys.exit(every(sys.argv[2:]))
VIEW, MODE, LANG, LIT, OUT = sys.argv[1:6]
SAMPLES = int(sys.argv[6]) if len(sys.argv) > 6 else 56
WIDTH = int(sys.argv[7]) if len(sys.argv) > 7 else 0
DARK = MODE == "dark"
BLUE = (0.022, 0.235, 1.0)

bpy.ops.wm.read_factory_settings(use_empty=True)
S = bpy.context.scene
spots = {}
table = bpy.data.collections.new("table")


def level(name, off, idle, work):
    """How bright something is, by whether its machine has the job."""
    return off if LIT == "off" else work if LIT == name else idle


# ---------------------------------------------------------------- materials

def mat(name, col, rough=0.4, metal=0.0, coat=0.0, emit=None, power=0.0, trans=0.0, ior=1.5, grain=0.0, aniso=0.0, coat_rough=0.05):
    m = bpy.data.materials.new(name)
    m.use_nodes = True
    t = m.node_tree
    b = t.nodes["Principled BSDF"]
    for key, value in {"Base Color": (*col, 1), "Roughness": rough, "Metallic": metal, "Coat Weight": coat, "Coat Roughness": coat_rough,
                       "Transmission Weight": trans, "IOR": ior, "Anisotropic": aniso}.items():
        b.inputs[key].default_value = value
    if emit:
        b.inputs["Emission Color"].default_value = (*emit, 1)
        b.inputs["Emission Strength"].default_value = power
    if grain:  # blasted and anodised: the shine is broken up very finely
        where, noise, bump = t.nodes.new("ShaderNodeTexCoord"), t.nodes.new("ShaderNodeTexNoise"), t.nodes.new("ShaderNodeBump")
        noise.inputs["Scale"].default_value, noise.inputs["Detail"].default_value = 170, 3
        bump.inputs["Strength"].default_value, bump.inputs["Distance"].default_value = grain, 0.004
        t.links.new(where.outputs["Object"], noise.inputs["Vector"])
        t.links.new(noise.outputs["Fac"], bump.inputs["Height"])
        t.links.new(bump.outputs["Normal"], b.inputs["Normal"])
    return m


ALU = mat("alu", (0.58, 0.59, 0.61) if DARK else (0.70, 0.71, 0.73), 0.30, 1.0, grain=0.035)
EDGE = mat("edge", (0.80, 0.81, 0.83), 0.12, 1.0)
GRAPH = mat("graph", (0.20, 0.205, 0.22) if DARK else (0.11, 0.113, 0.12), 0.36, 1.0, grain=0.05)
GRAPHEDGE = mat("graphedge", (0.30, 0.31, 0.33), 0.18, 1.0)
RUBBER = mat("rubber", (0.008, 0.008, 0.009), 0.65)
KEY = mat("key", (0.013, 0.013, 0.015), 0.42)
WELL = mat("well", (0.006, 0.006, 0.007), 0.6)
LEGEND = mat("legend", (0.75, 0.77, 0.8), 0.5, emit=(0.8, 0.88, 1), power=0.3 if DARK and LIT != "off" else 0.0)
HOLE = mat("hole", (0.0015, 0.0015, 0.0015), 0.7)
STEEL = mat("steel", (0.55, 0.56, 0.58), 0.25, 1.0)
BEZEL = mat("bezel", (0.002, 0.002, 0.0025), 0.06)
PAD = mat("pad", (0.60, 0.61, 0.63) if DARK else (0.72, 0.73, 0.75), 0.20, 1.0)
PADG = mat("padg", (0.17, 0.175, 0.19) if DARK else (0.095, 0.098, 0.105), 0.22, 1.0)
ONYX = mat("onyx", (0.012, 0.014, 0.019), 0.17, 0.0, 1.0, coat_rough=0.03)
ONYXEDGE = mat("onyxedge", (0.34, 0.36, 0.40), 0.10, 1.0)


# ---------------------------------------------------------------- shapes

def put(name, mesh, material, parent=None, at=(0, 0, 0)):
    o = bpy.data.objects.new(name, mesh)
    S.collection.objects.link(o)
    if material:
        mesh.materials.append(material)
    o.parent, o.location = parent, at
    return o


def smooth(mesh, angle=32):
    for p in mesh.polygons:
        p.use_smooth = True
    mesh.set_sharp_from_angle(angle=math.radians(angle))


def outline(w, d, r, n=12, soft=2.5):
    """A rectangle whose corners ease into the sides instead of starting at once. r: one, or one for each corner."""
    pts = []
    each = r if isinstance(r, tuple) else (r,) * 4
    for (sx, sy, flip), q in zip(((1, 1, 0), (-1, 1, 1), (-1, -1, 0), (1, -1, 1)), each):
        q = min(q * 1.22, w / 2 - 1e-4, d / 2 - 1e-4)
        cx, cy = sx * (w / 2 - q), sy * (d / 2 - q)
        for i in range(n + 1):
            a = math.radians(90 * (n - i if flip else i) / n)
            pts.append((cx + sx * q * max(math.cos(a), 0) ** (2 / soft), cy + sy * q * max(math.sin(a), 0) ** (2 / soft)))
    return pts


def loft(name, w, d, r, profile, material, parent=None, at=(0, 0, 0), n=12, edge=None, soft=2.5):
    """One outline carried along a profile of (inset, height[, material]). Closed at both ends."""
    bm = bmesh.new()
    rings = [[bm.verts.new((x, y, z)) for x, y in outline(w - 2 * i, d - 2 * i, tuple(max(q - i, 0.0015) for q in (r if isinstance(r, tuple) else (r,) * 4)), n, soft)] for i, z, *_ in profile]
    for (a, b), (_, _, *m) in zip(zip(rings, rings[1:]), profile):
        for k in range(len(a)):
            f = bm.faces.new((a[k], a[(k + 1) % len(a)], b[(k + 1) % len(a)], b[k]))
            f.material_index = m[0] if m else 0
    bm.faces.new(rings[0][::-1])
    bm.faces.new(rings[-1])
    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    o = put(name, mesh, material, parent, at)
    if edge:
        mesh.materials.append(edge)
    smooth(mesh)
    return o


def arc(i0, z0, i1, z1, n=6, out=True):
    """A quarter round from one point of a profile to the next. out: leaves upright and arrives flat."""
    pts = []
    for k in range(n + 1):
        a = math.radians(90 * k / n)
        pts.append((i0 + (i1 - i0) * ((1 - math.cos(a)) if out else math.sin(a)), z0 + (z1 - z0) * (math.sin(a) if out else (1 - math.cos(a)))))
    return pts


def cut(o, *tools):
    """Take the tools out of the object, once and for all."""
    for t in tools:
        b = o.modifiers.new("cut", "BOOLEAN")
        b.operation, b.object, b.solver = "DIFFERENCE", t, "EXACT"
        b.material_mode = "TRANSFER"
    bpy.context.view_layer.update()
    mesh = bpy.data.meshes.new_from_object(o.evaluated_get(bpy.context.evaluated_depsgraph_get()))
    o.modifiers.clear()
    o.data = mesh
    smooth(mesh)
    for t in tools:
        bpy.data.objects.remove(t)


def empty(name, at=(0, 0, 0), turn=0.0, parent=None):
    e = bpy.data.objects.new(name, None)
    S.collection.objects.link(e)
    e.location, e.rotation_euler, e.parent = at, (0, 0, math.radians(turn)), parent
    return e


def plate(name, w, d, r, h, material, parent, at, e=0.003):
    return loft(name, w, d, r, [(0, 0), (0, h - e), *arc(0, h - e, e, h, 3)], material, parent, at, 6)


def dots(name, places, r, material, parent, at=(0, 0, 0), upright=False, n=10):
    """Many small holes, as one mesh."""
    v, f = [], []
    for x, y in places:
        k = len(v)
        ring = [(x + r * math.cos(2 * math.pi * i / n), y + r * math.sin(2 * math.pi * i / n)) for i in range(n)]
        v += [(a, 0, b) if upright else (a, b, 0) for a, b in ring]
        f.append(tuple(range(k, k + n))[:: -1 if upright else 1])
    mesh = bpy.data.meshes.new(name)
    mesh.from_pydata(v, [], f)
    return put(name, mesh, material, parent, at)


def write(text, size, parent, at, material=LEGEND):
    c = bpy.data.curves.new("text", "FONT")
    c.body, c.size, c.align_x, c.align_y = text, size, "CENTER", "CENTER"
    return put("legend", c, material, parent, at)


def screen(w, h, picture, power, parent, at, r=0.0, crop=(0, 0, 1, 1)):
    pts = outline(w, h, r, 8) if r else [(-w / 2, -h / 2), (w / 2, -h / 2), (w / 2, h / 2), (-w / 2, h / 2)]
    mesh = bpy.data.meshes.new("screen")
    mesh.from_pydata([(x, 0, y + h / 2) for x, y in pts], [], [tuple(range(len(pts)))])
    a, b, c, d = crop
    for loop, uv in zip(mesh.loops, mesh.uv_layers.new().data):
        x, _, z = mesh.vertices[loop.vertex_index].co
        uv.uv = (a + (c - a) * (x / w + 0.5), b + (d - b) * z / h)
    m = mat("screen", (0.002, 0.002, 0.003), 0.05)
    tree = m.node_tree
    image = tree.nodes.new("ShaderNodeTexImage")
    image.image, image.interpolation = bpy.data.images.load(str(picture)), "Cubic"
    shader = tree.nodes["Principled BSDF"]
    tree.links.new(image.outputs[0], shader.inputs["Emission Color"])
    shader.inputs["Emission Strength"].default_value = power
    shader.inputs["Specular IOR Level"].default_value = 0
    return put("screen", mesh, m, parent, at)


def spill(parent, at, high, power=1.0):
    """Blue light on the table around what has the job."""
    light = bpy.data.lights.new("spill", "POINT")
    light.energy, light.color, light.shadow_soft_size = power * (14 if DARK else 9) * high / 0.3, (0.06, 0.34, 1), 0.10
    o = put("spill", light, None, parent, (at[0], at[1], high))
    o.visible_glossy = False
    o.light_linking.receiver_collection = table


def glow(name, parent, w, d, r, z=0.012):
    """What a machine says when it has the job: light from under it, on the table."""
    p = level(name, 0, 0.0, 34 if DARK else 20)
    if p:
        loft("glow", w, d, r, [(0, 0), (0, 0.012)], mat("glow", (0, 0, 0), emit=BLUE, power=p), parent, (0, 0, z))
        for x in (-0.3, 0.3) if w > 2 else (0,):
            spill(parent, (x * w, -d / 2 - 0.42, 0), 0.30, 0.8)


def led(name, parent, at, r=0.011):
    p = level(name, 0, 2.5, 40)
    dots("led", [(0, 0)], r, mat("led", (0.01, 0.01, 0.01), emit=BLUE if LIT == name else (0.9, 0.95, 1), power=p * (0.35 if LIT == name else 1)), parent, at, True, 20)


# ---------------------------------------------------------------- the laptop

ROWS = [
    [("esc", 1.5)] + [(f"F{i}", 1) for i in range(1, 13)] + [("", 1)],
    [(c, 1) for c in ("~\n`", "!\n1", "@\n2", "#\n3", "$\n4", "%\n5", "^\n6", "&\n7", "*\n8", "(\n9", ")\n0", "_\n-", "+\n=")] + [("delete", 1.5)],
    [("tab", 1.5)] + [(c, 1) for c in "QWERTYUIOP"] + [("{\n[", 1), ("}\n]", 1), ("|\n\\", 1)],
    [("caps lock", 1.75)] + [(c, 1) for c in "ASDFGHJKL"] + [(":\n;", 1), ("\"\n'", 1), ("return", 1.75)],
    [("shift", 2.25)] + [(c, 1) for c in "ZXCVBNM"] + [("<\n,", 1), (">\n.", 1), ("?\n/", 1), ("shift", 2.25)],
    [("fn", 1), ("control", 1), ("option", 1), ("command", 1.25), ("", 5), ("command", 1.25), ("option", 1), ("<", 1), ("^v", 1), (">", 1)],
]


def keyboard(g, w, d, at, legends=True):
    """Every key its own cap, with what is written on it."""
    x0, y0, z = at[0] - w / 2, at[1] + d / 2, at[2]
    unit, tall = w / 14.5, d / 6
    gap = unit * 0.15

    def cap(x, y, cw, ch):
        loft("key", cw, ch, unit * 0.13, [(0, 0), (0.002, 0.016), *arc(0.002, 0.016, 0.009, 0.0215, 4), (0.03, 0.0205)], KEY, g, (x, y, z), 5)
    for j, row in enumerate(ROWS):
        x = x0
        for label, width in row:
            cx, cy, cw, ch = x + width * unit / 2, y0 - (j + 0.5) * tall, width * unit - gap, tall - gap
            if label == "^v":
                for s in (-1, 1):
                    cap(cx, cy + s * tall * 0.222, cw, ch / 2 - gap * 0.18)
            elif label in "<>" and label and j == 5:
                cap(cx, cy - tall * 0.222, cw, ch / 2 - gap * 0.18)
            else:
                cap(cx, cy, cw, ch)
                if legends and label:
                    size = unit * (0.33 if len(label) == 1 else 0.23 if "\n" in label else 0.175)
                    off = (cw * 0.5 - unit * 0.1 - len(label) * size * 0.27) * (-1 if x < at[0] else 1) if len(label) > 3 else 0
                    write(label, size, g, (cx + off, cy - (0 if len(label) < 4 else ch * 0.24), z + 0.0235))
            x += width * unit


def laptop(name, at, turn, w, d, h, r, body, edge, pad, picture, power, opening, rim, chin, lid=0.036, new=True):
    g = empty(name, at, turn)
    z0 = 0.022  # it stands on its feet, not on its belly
    top, e = z0 + h, 0.007
    base = loft("base", w, d, r, [(0.10, z0), (0.05, z0 + 0.003), *arc(0.05, z0 + 0.003, 0, z0 + 0.034, 7, False), (0, top - e), *[(i, z, 1) for i, z in arc(0, top - e, e, top, 4)], (e + 0.004, top)], body, g, n=16, edge=edge)
    kw, kd, ky = w * (0.825 if new else 0.86), d * 0.455, d * 0.175
    tools = [loft("well", kw + 0.045, kd + 0.045, 0.045, [(0, top - 0.030), (0, top + 0.05)], WELL, g, (0, ky, 0))]
    # the scoop for the finger that opens it
    tools.append(loft("scoop", 0.52, 0.10, 0.045, [(0.022, top - 0.030), *arc(0.022, top - 0.030, 0, top - 0.008, 5, False), (0, top + 0.02)], body, g, (0, -d / 2 - 0.018, 0)))
    for s, things in ((-1, ((0.38, 0.13), (0.14, 0.085), (-0.02, 0.085))), (1, ((0.36, 0.14), (0.14, 0.085), (-0.10, 0.24)))):
        for y, ww in things:
            tools.append(loft("port", 0.06, ww, 0.016, [(0, z0 + h * 0.52 - 0.017), (0, z0 + h * 0.52 + 0.017)], HOLE, g, (s * w / 2, d * y + d * 0.06, 0)))
    bpy.context.view_layer.update()
    cut(base, *tools)
    keyboard(g, kw, kd, (0, ky, top - 0.028))
    pw, pd, py = w * (0.40 if new else 0.38), d * (0.335 if new else 0.30), -d * (0.275 if new else 0.275)
    plate("gap", pw + 0.012, pd + 0.012, 0.045, 0.0012, HOLE, g, (0, py, top - 0.0004), 0.0003)
    plate("pad", pw, pd, 0.04, 0.0022, pad, g, (0, py, top - 0.0004), 0.001)
    if new:
        step = 0.021
        side = (w - kw - 0.045) / 2
        for s in (-1, 1):
            cx = s * (w / 2 - side / 2)
            dots("grille", [(cx + (i - 3.5) * step + (j % 2) * step / 2, ky - kd / 2 + j * step * 0.866) for i in range(8) for j in range(int(kd / step / 0.866) + 1)], 0.0062, HOLE, g, (0, 0, top + 0.0006))
    for x in (-1, 1):
        for y in (-1, 1):
            loft("foot", 0.22, 0.10, 0.05, [(0, 0), (0, z0 + 0.01)], RUBBER, g, (x * (w / 2 - 0.32), y * (d / 2 - 0.22), 0))
    # the barrel between the two halves, then the lid
    back = d / 2 - 0.045
    bpy.ops.mesh.primitive_cylinder_add(radius=0.030, depth=w * 0.90, vertices=40)
    barrel = bpy.context.object
    barrel.data.materials.append(RUBBER if new else GRAPHEDGE)
    barrel.parent, barrel.rotation_euler, barrel.location = g, (0, math.radians(90), 0), (0, back + 0.022, top + 0.004)
    smooth(barrel.data)
    hinge = empty("hinge", (0, back, top + 0.014), parent=g)
    hinge.rotation_euler = (math.radians(90 - opening), 0, 0)
    up = d - 0.02
    f = 0.006
    low = 0.035  # the lower corners, where the lid meets the hinge, are almost square
    shell = loft("lid", w, up, (low, low, r, r), [(0.004, 0), *arc(0.004, 0, 0, 0.005, 3, False), (0, lid - 0.016), *arc(0, lid - 0.016, 0.022, lid, 7), (0.05, lid + 0.001)], body, hinge, (0, 0, up / 2 + 0.012), 16)
    shell.rotation_euler = (math.radians(-90), 0, 0)
    glass = loft("glass", w - 2 * f, up - 2 * f, (low - f, low - f, r - f, r - f), [(0, 0), (0, 0.003)], BEZEL, hinge, (0, -0.0022, up / 2 + 0.012), 16)
    glass.rotation_euler = (math.radians(-90), 0, 0)
    sw, sh = w - 2 * rim, up - rim - chin
    screen(sw, sh, picture, power, hinge, (0, -0.0026, chin + 0.012))
    if new:  # where the camera is
        notch = loft("notch", 0.34, 0.07, 0.022, [(0, 0), (0, 0.0006)], BEZEL, hinge, (0, -0.0030, up + 0.012 - rim - 0.014), 8)
        notch.rotation_euler = (math.radians(-90), 0, 0)
    dots("camera", [(0, 0)], 0.011, mat("lens", (0.01, 0.015, 0.05), 0.05), hinge, (0, -0.0042, up + 0.012 - rim * (0.9 if new else 0.5)), True, 24)
    glow(name, g, w - 0.35, d - 0.35, 0.1)
    bpy.context.view_layer.update()
    spots[name] = hinge.matrix_world @ Vector((0, 0, d))


def mac(at, turn):
    laptop("mac", at, turn, 3.12, 2.21, 0.096, 0.13, ALU, EDGE, PAD, HERE / f"screens/mac.{LANG}.{MODE}.webp", level("mac", *((0, 0.85, 1.7) if DARK else (0, 0.62, 0.95))), 108, 0.044, 0.088)


def old(at, turn):
    laptop("old", at, turn, 3.2, 2.2, 0.155, 0.075, GRAPH, GRAPHEDGE, PADG, HERE / "screens/old.webp", level("old", *((0, 0.8, 1.9) if DARK else (0, 0.70, 1.1))), 104, 0.10, 0.17, 0.055, False)


# ---------------------------------------------------------------- the small ones

def socket(g, x, y, z, w, h, r, tongue=True, rim=None):
    """An opening in the front with its contacts inside. Returns the tool that cuts it."""
    if tongue:
        loft("tongue", w * 0.66, 0.05, 0.003, [(0, 0), (0, h * 0.26)], STEEL if rim is None else rim, g, (x, y + 0.045, z - h * 0.13), 4)
    t = loft("hole", w, h, r, [(0, -0.07), (0, 0.05)], HOLE, g, (x, y, z), 10, soft=2.05)
    t.rotation_euler = (math.radians(90), 0, 0)
    return t


def mini(at, turn):
    g = empty("mini", at, turn)
    w, h, z = 1.27, 0.49, 0.030
    body = loft("body", w, w, 0.25, [(0.09, z), *arc(0.03, z, 0, z + 0.028, 6, False), (0, h - 0.024), *arc(0, h - 0.024, 0.024, h, 8), (0.3, h + 0.0015)], ALU, g, n=28)
    loft("foot", 1.06, 1.06, 0.40, [(0.02, 0), (0, 0.004), (0, z + 0.02)], RUBBER, g, n=24)
    y = -w / 2
    tools = [socket(g, x, y, 0.20, 0.096, 0.036, 0.0178) for x in (-0.355, -0.215)]
    tools.append(socket(g, 0.235, y, 0.20, 0.046, 0.046, 0.0229, False))
    bpy.context.view_layer.update()
    cut(body, *tools)
    led("mini", g, (0.385, y - 0.0006, 0.20), 0.0105)
    glow("mini", g, 1.13, 1.13, 0.42)
    spots["mini"] = Vector(at) + Vector((0, 0, h + 0.05))


def pc(at, turn):
    """The mini PC: a dark case, fins over the left of its front, a ring around the switch."""
    g = empty("pc", at, turn)
    w, d, h, z = 1.20, 1.15, 0.50, 0.035
    body = loft("body", w, d, 0.085, [(0.03, z), *arc(0.018, z, 0, z + 0.018, 4, False), (0, h - 0.016), *[(i, q, 1) for i, q in arc(0, h - 0.016, 0.016, h, 5)], (0.05, h)], GRAPH, g, n=12, edge=GRAPHEDGE)
    for s in (-1, 1):
        for t in (-1, 1):
            loft("foot", 0.16, 0.16, 0.079, [(0, 0), (0, z + 0.01)], RUBBER, g, (s * 0.42, t * 0.40, 0))
    y = -d / 2
    n, left = 19, -w / 2 + 0.11
    fins = []
    for i in range(n):
        t = loft("fin", 0.0145, h - z - 0.15, 0.007, [(0, -0.05), (0, 0.045)], HOLE, g, (left + i * 0.0265, y, (h + z) / 2), 5, soft=2.05)
        t.rotation_euler = (math.radians(90), 0, 0)
        fins.append(t)
    blue = mat("usb", (0.02, 0.10, 0.42), 0.4)
    fins += [socket(g, 0.115, y, 0.345, 0.150, 0.062, 0.006, True, blue), socket(g, 0.115, y, 0.195, 0.150, 0.062, 0.006, True, blue), socket(g, 0.30, y, 0.195, 0.092, 0.034, 0.0165), socket(g, 0.30, y, 0.345, 0.044, 0.044, 0.0219, False)]
    bpy.context.view_layer.update()
    cut(body, *fins)
    for rr, dy, m in ((0.052, 0.0, GRAPHEDGE), (0.043, 0.002, mat("ring", (0.01, 0.01, 0.012), 0.3, emit=BLUE if LIT == "pc" else (0.85, 0.92, 1), power=level("pc", 0, 0.6, 22))), (0.036, 0.004, GRAPH)):
        b = loft("switch", rr * 2, rr * 2, rr * 0.819, [(0, 0), (0, 0.004), (0.003, 0.006)], m, g, (0.455, y - dy, 0.27), 16, soft=2.0)
        b.rotation_euler = (math.radians(90), 0, 0)
    step = 0.034
    dots("vent", [(i * step + (j % 2) * step / 2, j * step * 0.866) for i in range(-13, 14) for j in range(-15, 16) if (i * step) ** 2 + (j * step * 0.866) ** 2 < 0.19], 0.0108, HOLE, g, (0, 0, h + 0.0006), n=6)
    glow("pc", g, w - 0.14, d - 0.14, 0.08)
    spots["pc"] = Vector(at) + Vector((0, 0, h + 0.05))


def clear(name, tint=(0.97, 0.985, 1.0), ior=1.46, deep=0.0, dye=(0.3, 0.6, 1)):
    """Solid glass: clear at the surface, coloured by its depth."""
    m = bpy.data.materials.new(name)
    m.use_nodes = True
    t = m.node_tree
    t.nodes.remove(t.nodes["Principled BSDF"])
    g = t.nodes.new("ShaderNodeBsdfGlass")
    g.inputs["Color"].default_value, g.inputs["Roughness"].default_value, g.inputs["IOR"].default_value = (*tint, 1), 0.0, ior
    out = t.nodes["Material Output"]
    # light goes through it on its way to the table: a shadow of glass, not of stone
    way, see, mix = t.nodes.new("ShaderNodeLightPath"), t.nodes.new("ShaderNodeBsdfTransparent"), t.nodes.new("ShaderNodeMixShader")
    see.inputs[0].default_value = (*[0.25 + 0.55 * c for c in dye], 1)
    t.links.new(way.outputs["Is Shadow Ray"], mix.inputs[0])
    t.links.new(g.outputs[0], mix.inputs[1])
    t.links.new(see.outputs[0], mix.inputs[2])
    t.links.new(mix.outputs[0], out.inputs["Surface"])
    if deep:
        v = t.nodes.new("ShaderNodeVolumeAbsorption")
        v.inputs["Color"].default_value, v.inputs["Density"].default_value = (*dye, 1), deep
        t.links.new(v.outputs[0], out.inputs["Volume"])
    return m


def cloud(at, turn, size=1.22):
    g = empty("cloud", at, turn)
    e = size * 0.055
    loft("glass block", size, size, e * 1.2, [(e, 0.004), *arc(e, 0.004, 0, 0.004 + e, 8, False), (0, size - e), *arc(0, size - e, e, size, 8)], clear("block", deep=0.16, dye=(0.55, 0.78, 1)), g, n=12)
    k = size * 0.30
    q = 0.02
    core = mat("core", (0.01, 0.10, 0.75), 0.18, 0.0, 1.0, emit=BLUE, power=level("cloud", 0.0, 0.07, 1.0 if DARK else 0.8))
    loft("core", k, k, 0.05, [(q, 0), *arc(q, 0, 0, q, 5, False), (0, k - q), *arc(0, k - q, q, k, 5)], core, g, (0, 0, size * 0.35), 8)
    if LIT == "cloud":
        spill(g, (0, -size * 0.75, 0), 0.32)
    spots["cloud"] = Vector(at) + Vector((0, 0, size + 0.05))


# ---------------------------------------------------------------- the mark

def mark(at, turn, size=3.3):
    k, thick = size / 47.3, size * 0.17
    g = empty("mark", at, turn)
    pts = [((x - 27) * k, (56.3 - y) * k) for x, y in [(25.9, 9), (37.3, 9), (49.1, 35.2), (37, 35.2), (31.4, 22.8), (17.1, 55.5), (5.2, 55.5)]]
    bm = bmesh.new()
    face = bm.faces.new([bm.verts.new((x, y, 0)) for x, y in pts])
    bm.normal_update()
    if face.normal.z > 0:
        face.normal_flip()
    grown = bmesh.ops.extrude_face_region(bm, geom=[face])["geom"]
    bmesh.ops.translate(bm, vec=(0, 0, thick), verts=[v for v in grown if isinstance(v, bmesh.types.BMVert)])
    upright = [e for e in bm.edges if abs(e.verts[0].co.z - e.verts[1].co.z) > 1e-4]
    bmesh.ops.bevel(bm, geom=upright, offset=size * 0.013, segments=8, affect="EDGES", profile=0.5)
    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new("A")
    bm.to_mesh(mesh)
    bm.free()
    a = put("A", mesh, mat("slate", (0.16, 0.17, 0.20) if DARK else (0.05, 0.052, 0.06), 0.40, 1.0, 0.3) if VIEW.startswith("hub") else ONYX, g, (0, thick / 2, 0))
    mesh.materials.append(ONYXEDGE)
    a.rotation_euler = (math.radians(90), 0, 0)
    b = a.modifiers.new("edge", "BEVEL")
    b.width, b.segments, b.limit_method, b.angle_limit, b.material, b.harden_normals = size * 0.0068, 3, "ANGLE", math.radians(60), 1, True
    smooth(mesh, 40)
    R = 7.6 * k

    def ball(name, r, m):
        bpy.ops.mesh.primitive_uv_sphere_add(radius=r, segments=160, ring_count=80)
        o = bpy.context.object
        o.name = name
        o.data.materials.append(m)
        o.parent, o.location = g, (25 * k, 0, R + 0.002)
        for p in o.data.polygons:
            p.use_smooth = True
        return o
    ball("ball", R, clear("ball", deep=0.9 if DARK else 0.7, dye=(0.10, 0.34, 1.0), ior=1.45))
    # the light in it: brightest in the middle, gone at the rim
    m = bpy.data.materials.new("heart")
    m.use_nodes = True
    t = m.node_tree
    b = t.nodes["Principled BSDF"]
    b.inputs["Base Color"].default_value, b.inputs["Roughness"].default_value = (0.004, 0.05, 0.55, 1), 0.35
    p = level("orb", 0.0, 0.9 if DARK else 0.75, 1.25 if DARK else 1.0)
    q = level("orb", 0.0, 1.0, 1.35)  # lights up by getting clearer, not whiter
    where, parts, ramp = t.nodes.new("ShaderNodeTexCoord"), t.nodes.new("ShaderNodeSeparateXYZ"), t.nodes.new("ShaderNodeValToRGB")
    ramp.color_ramp.interpolation = "EASE"
    steps = ramp.color_ramp.elements
    steps[0].color, steps[1].color = (0.06 * p * q, 0.42 * p * q, 1.0 * p, 1), (0.0, 0.012 * p * q * q, 0.14 * p * q * q, 1)
    mid = steps.new(0.42)
    mid.color = (0.003 * p, 0.12 * p * q, 0.95 * p, 1)
    t.links.new(where.outputs["Generated"], parts.inputs[0])
    t.links.new(parts.outputs["Z"], ramp.inputs["Fac"])
    t.links.new(ramp.outputs["Color"], b.inputs["Emission Color"])
    b.inputs["Emission Strength"].default_value = 1
    ball("heart", R * 0.687, m)
    bpy.context.view_layer.update()
    orb = g.matrix_world @ Vector((25 * k, 0, R))
    if LIT == "orb":
        spill(g, (25 * k, -R * 0.9, 0), size * 0.11)
    spots["orb"], spots["mark"] = orb + Vector((0, 0, R)), g.matrix_world @ Vector((3 * k, 0, size))


def tower(at, turn):
    """The old gaming PC: a case with a glass side, and what one expects to see through it."""
    g, w, d, h = empty("tower", at, turn), 2.05, 1.0, 2.12
    t, z = 0.045, 0.09
    for x in (-1, 1):
        loft("leg", 0.20, d * 0.92, 0.05, [(0.01, 0), (0, 0.006), (0, z)], RUBBER, g, (x * 0.74, 0, 0))
    edge = [(i, q, 1) for i, q in arc(0, t - 0.008, 0.008, t, 4)]
    loft("floor", w, d, 0.05, [(0.006, 0), *arc(0.006, 0, 0, 0.006, 3, False), (0, t - 0.008), *edge], GRAPH, g, (0, 0, z), edge=GRAPHEDGE)
    loft("roof", w, d, 0.05, [(0.006, 0), *arc(0.006, 0, 0, 0.006, 3, False), (0, t - 0.008), *edge], GRAPH, g, (0, 0, h), edge=GRAPHEDGE)
    plate("back", w - 0.02, t, 0.01, h - z - t, GRAPH, g, (0, d / 2 - t / 2 - 0.006, z + t))
    for x in (-1, 1):
        plate("side", t, d - 0.02, 0.012, h - z - t, GRAPH, g, (x * (w / 2 - t / 2 - 0.004), 0, z + t))
    step = 0.036
    dots("vent", [(i * step + (j % 2) * step / 2, j * step * 0.866) for i in range(-22, 23) for j in range(-9, 10)], 0.0115, HOLE, g, (0, 0, h + t + 0.0006), n=6)
    pane = plate("glass pane", w - 0.03, 0.014, 0.004, h - z - t - 0.012, clear("pane", ior=1.12, dye=(0.8, 0.9, 1)), g, (0, -d / 2 + 0.014, z + t + 0.006))
    pane.visible_shadow = False
    for x in (-1, 1):
        for q in (z + 0.16, h - 0.10):
            loft("screw", 0.05, 0.05, 0.0249, [(0, 0), (0, 0.010), (0.004, 0.013)], STEEL, g, (x * (w / 2 - 0.10), -d / 2 + 0.005, q), soft=2.0).rotation_euler = (math.radians(90), 0, 0)
    shroud = 0.50
    plate("shroud", w - 0.12, d - 0.10, 0.02, shroud - z - t, GRAPH, g, (0, 0.01, z + t), 0.008)
    back = d / 2 - 0.07
    board = mat("board", (0.010, 0.011, 0.014), 0.45, 0.0, 0.3)
    plate("board", 1.22, 0.02, 0.005, 1.34, board, g, (0.20, back - 0.01, 0.62))
    for x, q, bw, bh in ((-0.30, 1.66, 0.16, 0.24), (-0.02, 1.80, 0.50, 0.12), (0.10, 0.72, 0.62, 0.10), (0.62, 0.80, 0.24, 0.24)):
        plate("heatsink", bw, 0.10, 0.02, bh, ALU if bw == 0.24 else GRAPH, g, (x + 0.05, back - 0.07, q), 0.006)
    ring = mat("ring", (0.01, 0.04, 0.25), 0.3, emit=BLUE, power=level("tower", 0.0, 0.4, 1.5))
    for i in range(4):  # memory
        plate("memory", 0.028, 0.15, 0.004, 0.50, ALU, g, (0.52 + i * 0.055, back - 0.10, 1.24), 0.003)
        plate("bar", 0.020, 0.012, 0.003, 0.47, ring, g, (0.52 + i * 0.055, back - 0.181, 1.255), 0.002)
    loft("pump", 0.34, 0.34, 0.169, [(0, 0), (0, 0.15), *arc(0, 0.15, 0.015, 0.165, 4)], ONYX, g, (0.16, back - 0.02, 1.47), 20, soft=2.0).rotation_euler = (math.radians(90), 0, 0)
    for s_ in (-0.05, 0.05):  # its two hoses
        cable([(0.16 + s_, back - 0.14, 1.60), (0.10 + s_, back - 0.30, 1.86), (-0.20 + s_, back - 0.26, 2.00)], RUBBER, 0.026, g)
    card = loft("card", 1.34, 0.50, 0.045, [(0.01, 0), *arc(0.01, 0, 0, 0.012, 3, False), (0, 0.225), *[(i, q, 1) for i, q in arc(0, 0.225, 0.014, 0.24, 4)]], GRAPH, g, (0.14, 0.02, 0.86), edge=GRAPHEDGE)
    plate("bar", 0.92, 0.008, 0.002, 0.014, ring, g, (0.14, -0.233, 1.04), 0.002)
    blades = mat("blades", (0.02, 0.021, 0.025), 0.35)

    def fan(x, y, q, r, lying=False):
        f = empty("fan", (x, y, q), 0, g)
        f.rotation_euler = (0 if lying else math.radians(90), 0, 0)
        loft("rim", 2 * r, 2 * r, r * 0.3 if not lying else r * 0.999, [(0, 0), (0, 0.09), (0.02, 0.09), (0.02, 0.0)], GRAPH, f, (0, 0, -0.045), 14)
        loft("dark", 2 * r - 0.03, 2 * r - 0.03, r * 0.98, [(0, 0), (0, 0.004)], HOLE, f, (0, 0, 0.045), 24, soft=2.0)
        bpy.ops.mesh.primitive_torus_add(major_radius=r * 0.90, minor_radius=0.012, major_segments=96, minor_segments=12)
        o = bpy.context.object
        o.data.materials.append(ring)
        o.parent, o.location = f, (0, 0, 0.052)
        smooth(o.data)
        loft("hub", r * 0.56, r * 0.56, r * 0.279, [(0, 0), (0, 0.02), *arc(0, 0.02, 0.012, 0.032, 4)], GRAPH, f, (0, 0, 0.045), 16, soft=2.0)
        for i in range(9):  # curved and pitched, as blades are
            a0, v = i * 2 * math.pi / 9, []
            for m in range(9):
                q_ = r * (0.27 + 0.57 * m / 8)
                for side in (0, 1):
                    a = a0 + 0.42 * (m / 8) ** 1.3 + side * 0.46
                    v.append((q_ * math.cos(a), q_ * math.sin(a), 0.050 + 0.024 * side))
            mesh = bpy.data.meshes.new("blade")
            mesh.from_pydata(v, [], [(2 * m, 2 * m + 2, 2 * m + 3, 2 * m + 1) for m in range(8)])
            smooth(mesh)
            put("blade", mesh, blades, f)
    for q in (0.76, 1.24, 1.72):
        fan(-0.74, -0.02, q, 0.225)
    glow("tower", g, w - 0.2, d - 0.2, 0.05)
    spots["tower"] = Vector(at) + Vector((0, 0, h + 0.1))


def slab(name, at, turn, w, h, r, picture, crop, lean=72):
    """A phone or a tablet on a stand."""
    g = empty(name, at, turn)
    stand = w * 0.52
    plate("stand", stand, 0.62, 0.06, 0.03, ALU, g, (0, 0.20, 0), 0.006)
    tip = empty("tip", (0, 0, 0.075), parent=g)
    tip.rotation_euler = (math.radians(lean - 90), 0, 0)
    arm = plate("arm", stand * 0.55, h * 0.62, 0.05, 0.022, ALU, tip, (0, 0.125, h * 0.31 - 0.04), 0.005)
    arm.rotation_euler = (math.radians(90), 0, 0)
    plate("lip", stand * 0.55, 0.16, 0.03, 0.022, ALU, tip, (0, 0.045, -0.024), 0.005)
    shell = loft("shell", w, h, r, [(0.014, 0), *arc(0.014, 0, 0, 0.014, 5, False), (0, 0.066), *arc(0, 0.066, 0.014, 0.08, 5)], ALU if not DARK else GRAPH, tip, (0, 0, h / 2), 16)
    shell.rotation_euler = (math.radians(-90), 0, 0)
    face = loft("glass", w - 0.020, h - 0.020, r - 0.010, [(0, 0), (0, 0.004)], BEZEL, tip, (0, -0.0022, h / 2), 16)
    face.rotation_euler = (math.radians(-90), 0, 0)
    rim = 0.045 if h > w else 0.075
    screen(w - 2 * rim, h - 2 * rim, picture, 1.15 if DARK else 0.74, tip, (0, -0.0030, rim), r - rim if h > w else 0.03, crop)
    bpy.context.view_layer.update()
    spots[name] = tip.matrix_world @ Vector((0, 0, h))


def cable(points, material, r=0.022, parent=None):
    """A line through the points. Two numbers: it lies on the table."""
    curve = bpy.data.curves.new("cable", "CURVE")
    curve.dimensions, curve.bevel_depth, curve.bevel_resolution, curve.resolution_u = "3D", r, 6, 40
    line = curve.splines.new("BEZIER")
    line.bezier_points.add(len(points) - 1)
    for p, at in zip(line.bezier_points, points):
        p.co = at if len(at) == 3 else (*at, r)
        p.handle_left_type = p.handle_right_type = "AUTO"
    return put("cable", curve, material, parent)


def hub(at):
    """The mark on a round base, with the four extensions docked in front."""
    g = empty("hub", at)
    R = 2.05
    loft("plinth", 2 * R, 2 * R, R * 0.8196, [(0.05, 0.055), *arc(0.05, 0.055, 0, 0.085, 5, False), (0, 0.262), *[(i, q, 1) for i, q in arc(0, 0.262, 0.018, 0.28, 5)], (0.05, 0.28), (0.056, 0.274), (0.075, 0.274), (0.081, 0.28)], ONYX, g, n=40, edge=ONYXEDGE, soft=2.0)
    loft("glow", 2 * R - 0.10, 2 * R - 0.10, (R - 0.05) * 0.8196, [(0, 0), (0, 0.056)], mat("glow", (0, 0, 0), emit=BLUE, power=4.0 if DARK else 2.4), g, n=40, soft=2.0)
    bpy.context.view_layer.update()
    mark((at[0] - 0.12, at[1] + 0.35, 0.28), -8, 2.25)
    for i, name in enumerate(("skill", "mcp", "plugin", "hook")):
        x = -1.02 + i * 0.68
        y = -math.sqrt(R * R - x * x) - 0.02
        t = empty(name, (x, y + 0.42, 0.28), math.degrees(math.atan2(x, -y)) * 0.55, g)
        loft("tile", 0.50, 0.50, 0.11, [(0.006, 0), (0, 0.006), (0, 0.095), *[(i_, q, 1) for i_, q in arc(0, 0.095, 0.014, 0.11, 5)]], ALU, t, n=14, edge=EDGE)
        loft("dish", 0.17, 0.17, 0.0849, [(0, 0), (0, 0.0015)], HOLE, t, (0, 0, 0.1095), 16, soft=2.0)
        loft("pin", 0.115, 0.115, 0.0574, [(0, 0), (0, 0.004)], mat("pin", (0, 0, 0), emit=BLUE, power=1.6 if DARK else 1.2), t, (0, 0, 0.1095), 16, soft=2.0)
        bpy.context.view_layer.update()
        spots[name] = t.matrix_world @ Vector((0, -0.1, 0.1))


# ---------------------------------------------------------------- what stands where

STEEP = VIEW.startswith("hub") or VIEW == "tall"  # seen from above, where the table would mirror the lights themselves
cam = dict(at=(0, -27, 4.1), to=(0, 0, 2.72), lens=73 * 1.6 / 2.4, size=(4608, 1920), stop=1.6, near=(0, -0.9, 1))
if VIEW == "wide":  # far wider than what stands in it, so that it can be cut to any window
    mark((-0.28, 1.5, 0), -10, 2.8)
    mac((-3.30, -0.25, 0), 14)
    old((3.38, 0.05, 0), -14)
    mini((0.02, -1.75, 0), -13)
    pc((5.62, -1.25, 0), -19)
    cloud((-5.60, -0.95, 0), 31, 1.10)
elif VIEW == "tall":
    mark((-0.75, 3.7, 0), -10, 3.35)
    mac((-1.85, -0.75, 0), 14)
    old((2.52, 0.70, 0), -16)
    mini((0.55, -3.0, 0), -15)
    pc((2.50, -2.15, 0), -20)
    cloud((-1.85, -4.0, 0), 28, 1.05)
    cam.update(at=(0, -27, 7.6), to=(0.05, 0, 2.3), lens=112, size=(1620, 1800))
elif VIEW in ("hub", "hub-tall"):
    phone, web = HERE.parent / f"app-phone.{LANG}.webp", HERE.parent / f"app.{LANG}.{MODE}.webp"
    wire = mat("wire", (0.01, 0.05, 0.3), 0.3, emit=BLUE, power=1.5 if DARK else 1.1)
    voice = mat("voice", (0.35, 0.36, 0.38) if DARK else (0.30, 0.31, 0.33), 0.35, emit=(0.8, 0.9, 1), power=0.25 if DARK else 0)
    part, page = (0.03, 0.02, 0.97, 0.98), (0.012, 0.018, 0.988, 0.982)
    if VIEW == "hub-tall":
        hub((0, 0, 0))
        slab("phone", (-1.65, -4.9, 0), 10, 0.96, 1.96, 0.15, phone, part)
        slab("tablet", (0.85, -4.9, 0), -8, 2.7, 1.80, 0.11, web, page)
        mac((-1.75, 6.0, 0), 8)
        old((1.95, 6.3, 0), -10)
        mini((-2.5, 2.9, 0), 10)
        pc((1.25, 3.55, 0), -8)
        cloud((3.05, 2.1, 0), -14, 1.10)
        for line in ([(-0.9, 1.75), (-1.3, 3.1), (-1.6, 5.2)], [(0.35, 1.95), (0.25, 3.6), (1.0, 5.5)], [(-1.65, 1.1), (-2.2, 1.6), (-2.45, 2.4)], [(0.9, 1.75), (1.1, 2.4), (1.2, 3.1)], [(1.85, 0.75), (2.4, 1.1), (2.9, 1.6)]):
            cable(line, wire, 0.017)
        for line in ([(-1.65, -4.7), (-1.5, -3.3), (-1.05, -1.75)], [(0.85, -4.7), (0.95, -3.3), (0.85, -1.85)]):
            cable(line, voice, 0.016)
        cam.update(at=(0, -26, 18.5), to=(0, 0.75, 0.45), lens=120, size=(1620, 2070), stop=3, near=(0, 0, 1))
    else:
        hub((-1.5, 0, 0))
        slab("phone", (-5.75, -1.9, 0), 18, 0.96, 1.96, 0.15, phone, part)
        slab("tablet", (-5.9, 1.6, 0), 14, 2.7, 1.80, 0.11, web, page)
        mac((3.15, 2.9, 0), -8)
        old((6.9, 2.6, 0), -18)
        mini((2.5, -0.1, 0), -12)
        pc((4.75, -0.75, 0), -14)
        cloud((6.75, -1.5, 0), -16, 1.10)
        for line in ([(0.0, 1.35), (1.3, 1.75), (2.6, 2.2)], [(0.35, 0.8), (2.6, 1.15), (4.6, 0.95), (6.4, 1.8)], [(0.5, 0.05), (1.2, 0.0), (2.2, -0.1)], [(0.3, -0.95), (1.8, -1.45), (3.4, -1.3), (4.5, -0.9)], [(-0.3, -1.6), (1.6, -2.55), (4.4, -2.5), (6.5, -1.7)]):
            cable(line, wire, 0.017)
        for line in ([(-5.7, -1.75), (-4.6, -1.75), (-3.2, -1.05)], [(-5.8, 1.7), (-4.5, 1.25), (-3.35, 0.75)]):
            cable(line, voice, 0.016)
        cam.update(at=(0, -26, 14.5), to=(0.55, 1.35, 0.45), lens=65, size=(3600, 1875), stop=3, near=(0, 0, 1))
elif VIEW == "orb":
    mark((0, 0, 0), -14)
    cam.update(at=(2.0, -10.5, 1.15), to=(0.62, 0, 0.92), lens=80, size=(3600, 2025), stop=0.8, near=tuple(spots["orb"] - Vector((0, 0.5, 0.5))))
elif VIEW == "lamp":
    mini((0, 0, 0), -14)
    mac((-3.6, 4.2, 0), 16)
    mark((3.1, 5.2, 0), -12)
    cam.update(at=(0.5, -9.0, 1.5), to=(0.0, 0, 0.78), lens=62, size=(3600, 2025), stop=0.7, near=(0.3, -0.6, 0.3))
elif VIEW in ALONE:
    turn, wide, tip = {"mac": (14, 5.0, 1.02), "old": (-14, 5.2, 1.05), "mini": (-16, 3.0, 0.3), "pc": (-18, 3.0, 0.3), "cloud": (28, 3.2, 0.60), "tower": (-16, 4.6, 1.08)}[VIEW]
    globals()[VIEW]((0, 0, 0), turn)
    cam.update(at=(0, -27, 5.6), to=(0, 0, tip), lens=36 * 27.5 / wide, size=(1440, 1080), stop=5, near=(0, 0, 0.5))
else:
    raise SystemExit(f"no view {VIEW}")

# ---------------------------------------------------------------- the room

profile = [(-40, 0), (9, 0)] + [(9 + 9 * math.sin(math.radians(a)), 9 - 9 * math.cos(math.radians(a))) for a in range(3, 91, 3)] + [(18, 40)]
if VIEW.startswith("hub"):
    profile = [(y if y <= 9 else y + 30, z) for y, z in profile]
mesh = bpy.data.meshes.new("room")
mesh.from_pydata([(x, y, z) for y, z in profile for x in (-60, 60)], [], [(2 * i, 2 * i + 1, 2 * i + 3, 2 * i + 2) for i in range(len(profile) - 1)])
for p in mesh.polygons:
    p.use_smooth = True
table.objects.link(put("room", mesh, mat("room", (0.0085, 0.0095, 0.012) if DARK else (0.74, 0.75, 0.765), 0.24 if DARK else 0.38)))
S.world = bpy.data.worlds.new("world")
S.world.use_nodes = True
air = S.world.node_tree.nodes["Background"]
air.inputs[0].default_value = (0.010, 0.012, 0.016, 1) if DARK else (0.84, 0.87, 0.91, 1)
air.inputs[1].default_value = 0.35 if DARK else 0.62

things = bpy.data.collections.new("things")
for o in S.objects:
    if o.type in ("MESH", "FONT", "CURVE") and not o.name.startswith(("room", "screen", "notch")) and o.name.split(".")[0] != "glass":
        things.objects.link(o)
machines = bpy.data.collections.new("machines")  # all but the A, which is polished and shows every light as it is
for o in things.objects:
    if o.name != "A":
        machines.objects.link(o)


def panel(at, to, w, h, power, col=(1, 1, 1), only=False, fall=2.0, floor=True):
    """A soft box that is bright in the middle and fades to its edges, so a shine has no outline."""
    mesh = bpy.data.meshes.new("panel")
    mesh.from_pydata([(-w / 2, -h / 2, 0), (w / 2, -h / 2, 0), (w / 2, h / 2, 0), (-w / 2, h / 2, 0)], [], [(0, 1, 2, 3)])
    for loop, uv in zip(mesh.uv_layers.new().data, ((-1, -1), (1, -1), (1, 1), (-1, 1))):
        loop.uv = uv
    m = bpy.data.materials.new("panel")
    m.use_nodes = True
    t = m.node_tree
    t.nodes.remove(t.nodes["Principled BSDF"])
    N, L = t.nodes.new, t.links.new

    def calc(op, a, b=None):
        n = N("ShaderNodeMath")
        n.operation = op
        for i, v in enumerate((a, b)):
            if v is None:
                continue
            if isinstance(v, (int, float)):
                n.inputs[i].default_value = v
            else:
                L(v, n.inputs[i])
        return n.outputs[0]
    uv, parts = N("ShaderNodeUVMap"), N("ShaderNodeSeparateXYZ")
    L(uv.outputs[0], parts.inputs[0])
    sides = []
    for k in (0, 1):
        q = calc("SUBTRACT", 1.0, calc("POWER", calc("ABSOLUTE", parts.outputs[k]), fall))
        sides.append(calc("MULTIPLY", q, q))
    e = N("ShaderNodeEmission")
    e.inputs[0].default_value = (*col, 1)
    back = N("ShaderNodeNewGeometry").outputs["Backfacing"]
    L(calc("MULTIPLY", calc("MULTIPLY", calc("MULTIPLY", sides[0], sides[1]), calc("SUBTRACT", 1.0, back)), power), e.inputs[1])
    L(e.outputs[0], t.nodes["Material Output"].inputs["Surface"])
    o = put("panel", mesh, m, None, at)
    o.rotation_euler = (Vector(to) - Vector(at)).to_track_quat("Z", "Y").to_euler()
    o.visible_camera = False
    o.visible_shadow = False
    if only:
        o.light_linking.receiver_collection = only if only is not True else things
    return o


only_a = bpy.data.collections.new("a")
if "A" in bpy.data.objects:
    only_a.objects.link(bpy.data.objects["A"])
if DARK:
    panel((0.5, 8.0, 7.2), (0, 0, 0.9), 15, 3.2, 3.5 if STEEP else 5 if VIEW in ALONE else 9, (0.90, 0.95, 1), only=STEEP)          # the line along every upper edge
    panel((-10, -1.0, 4.5), (-1, 0, 1), 3.2, 8, 7, (1, 0.975, 0.945), only=True)          # from the left, a little warm
    panel((11, -2.0, 4.2), (1, 0, 1), 3, 7, 5, (0.82, 0.90, 1), only=True)               # from the right, a little cold
    panel((0, -5, 12), (0, 0, 0), 16, 7, 0.6 if STEEP else 1.15, (0.92, 0.96, 1), only=True)                # tops
    panel((-11, -19, 9), (0, 0, 1.5), 12, 9, 1.5, (0.9, 0.94, 1), only=True)              # fronts
    panel((-4.5, -10, 2.0), (-0.5, 0, 0.5), 17, 5.0, 3.2, (0.93, 0.96, 1), only=machines)  # what the upright fronts see
    panel((-4.6, -8.6, 2.1), (-0.5, 1, 1.2), 7.5, 5.6, 2.5, (0.78, 0.87, 1), only=only_a, fall=1.4)  # the shine on the A. Nearer than the one before, which would hide it
    if STEEP:
        panel((0, 24, 27), (0, 2, 0), 46, 22, 0.55, (0.72, 0.84, 1))                      # a sheen on the table, as wide as the picture
    wall = bpy.data.lights.new("wall", "SPOT")  # a breath of light on the wall behind
    wall.energy, wall.color, wall.spot_size, wall.spot_blend, wall.shadow_soft_size = 5200, (0.30, 0.50, 1.0), math.radians(66), 1.0, 1.5
    o = put("wall light", wall, None, None, (0, 5, 9))
    o.rotation_euler = (Vector((0, 18, 3.5)) - Vector((0, 5, 9))).to_track_quat("-Z", "Y").to_euler()
    o.visible_glossy = False
    o.hide_render = VIEW.startswith("hub")
else:
    panel((-4.5, -10, 2.0), (-0.5, 0, 0.5), 17, 5.0, 1.6, (1, 1, 1), only=True)
    panel((-7, 3.5, 10), (0, 0, 0.6), 8, 8, 15, (1, 0.985, 0.96))
    panel((9, -3, 6), (0, 0, 0.8), 4, 8, 2.6, (0.90, 0.95, 1))
    panel((0, 4, 14), (0, 17, 8), 34, 10, 7)
    panel((-9, -18, 8), (0, 0, 1.5), 9, 7, 1.0, (1, 1, 1), only=True)

# ---------------------------------------------------------------- the picture

lens = bpy.data.cameras.new("camera")
S.camera = put("camera", lens, None, at=cam["at"])
S.camera.rotation_euler = (Vector(cam["to"]) - Vector(cam["at"])).to_track_quat("-Z", "Y").to_euler()
lens.lens, lens.sensor_width, lens.sensor_fit = cam["lens"], 36, "HORIZONTAL"
lens.dof.use_dof, lens.dof.aperture_fstop = True, cam["stop"]
lens.dof.focus_distance = (Vector(cam["near"]) - Vector(cam["at"])).length
found = bpy.context.preferences.addons["cycles"].preferences
for kind in ("METAL", "OPTIX", "CUDA", "NONE"):
    try:
        found.compute_device_type = kind
    except TypeError:
        continue
    found.get_devices()
    break
for d in found.devices:
    d.use = True
S.render.engine = "CYCLES"
C = S.cycles
C.device, C.samples, C.use_adaptive_sampling, C.use_denoising, C.denoiser = "GPU", SAMPLES, True, True, "OPENIMAGEDENOISE"
C.adaptive_threshold = 0.006
C.max_bounces, C.transmission_bounces, C.transparent_max_bounces, C.sample_clamp_indirect = 32, 32, 16, 5
S.render.resolution_x, S.render.resolution_y = (WIDTH, round(WIDTH * cam["size"][1] / cam["size"][0])) if WIDTH else cam["size"]
S.view_settings.view_transform, S.view_settings.exposure = "Khronos PBR Neutral", 0.5 if DARK else 0.42
f = S.render.image_settings
f.file_format, f.color_depth, f.compression = "PNG", "16", 20
PNG = Path(OUT).resolve() if OUT.endswith(".png") else Path(tempfile.gettempdir()) / (Path(OUT).stem + ".png")
S.render.filepath = str(PNG)
bpy.context.view_layer.update()
if OUT.endswith(".png"):
    seen = {name: world_to_camera_view(S, S.camera, at) for name, at in spots.items()}
    PNG.with_suffix(".json").write_text(json.dumps({name: [round(p.x, 4), round(1 - p.y, 4)] for name, p in seen.items()}))
bpy.ops.render.render(write_still=True)
if PNG != Path(OUT).resolve():  # 10 bits, so that a soft gradient shows no steps
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", PNG, "-vf", "scale=in_range=full:out_range=full:out_color_matrix=bt709,format=yuv420p10le", "-c:v", "libsvtav1", "-preset", "4", "-crf", "15",
                    "-color_range", "pc", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "iec61966-2-1", "-frames:v", "1", OUT], check=True)
    PNG.unlink()
