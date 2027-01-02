# /// script
# requires-python = "==3.13.*"
# dependencies = ["bpy==5.3.1"]
# ///
"""The photo studio of the website and the README: the mark and the machines as objects, rendered with Blender.

Run: uv run docs/readme/src/studio.py all            every picture, into site/assets/shots (about 20 minutes with a good GPU)
     uv run docs/readme/src/studio.py VIEW THEME LANG LIT OUT.png|webp [SAMPLES]

VIEW   wide, tall      the first screen, for a desktop and for a phone
       hub, hub-tall   the four parts of Alex, seen from above
       orb, lamp       close-ups
       mac mini pc old cloud tower   one machine alone
THEME  dark (night) or light (day)
LIT    what has the job: mac, mini, pc, old, cloud, tower, orb, or none. For one machine alone also off.

Next to a PNG goes OUT.json: where the things are in it, as shares of its width and height.
"""

import json
import math
import subprocess
import sys
from pathlib import Path

import bpy  # first: it brings the other two
import bmesh
from bpy_extras.object_utils import world_to_camera_view
from mathutils import Vector

HERE = Path(__file__).resolve().parent
ALONE = ("mac", "mini", "pc", "old", "cloud", "tower")


def every() -> None:
    """One process for each picture. What is there already is left alone, so it can be stopped and run again."""
    out = HERE.parents[2] / "site/assets/shots"
    out.mkdir(exist_ok=True)
    jobs = [(v, lang, lit) for v in ("wide", "tall") for lang in ("zh", "en") for lit in ("none", "mini", "mac", "old", "orb")]
    jobs += [(v, lang, "none") for v in ("hub", "hub-tall") for lang in ("zh", "en")] + [("orb", "", "orb"), ("lamp", "", "mini")]
    jobs += [(v, lang, lit) for v in ALONE for lang in (("zh", "en") if v == "mac" else ("",)) for lit in ("off", "none", v)]
    for view, lang, lit in jobs:
        for mode in ("dark", "light"):
            path = out / ("-".join(filter(None, (view, mode, lang, lit))) + ".webp")
            if not path.exists():
                print(path.name, flush=True)
                subprocess.run([sys.executable, __file__, view, mode, lang or "zh", lit, path], check=True, stdout=subprocess.DEVNULL)


if sys.argv[1:] == ["all"]:
    sys.exit(every())
VIEW, MODE, LANG, LIT, OUT = sys.argv[1:6]
SAMPLES = int(sys.argv[6]) if len(sys.argv) > 6 else 90
DARK = MODE == "dark"
BLUE = (0.022, 0.235, 1.0)

bpy.ops.wm.read_factory_settings(use_empty=True)
S = bpy.context.scene
spots: dict[str, Vector] = {}


def level(name: str, off: float, idle: float, work: float) -> float:
    """How bright something is, by whether its machine has the job."""
    return off if LIT == "off" else work if LIT == name else idle


# ---------------------------------------------------------------- materials


def mat(name, col, rough=0.4, metal=0.0, coat=0.0, emit=None, power=0.0, trans=0.0, ior=1.5):
    m = bpy.data.materials.new(name)
    m.use_nodes = True
    b = m.node_tree.nodes["Principled BSDF"]
    for key, value in {"Base Color": (*col, 1), "Roughness": rough, "Metallic": metal, "Coat Weight": coat, "Coat Roughness": 0.08, "Transmission Weight": trans, "IOR": ior}.items():
        b.inputs[key].default_value = value
    if emit:
        b.inputs["Emission Color"].default_value = (*emit, 1)
        b.inputs["Emission Strength"].default_value = power
    return m


ALU = mat("alu", (0.50, 0.51, 0.53) if DARK else (0.62, 0.63, 0.65), 0.32, 1.0)
SPACE = mat("space", (0.075, 0.078, 0.085), 0.36, 1.0)
BLACK = mat("black", (0.012, 0.012, 0.014), 0.42, 0.0, 0.3)
PLASTIC = mat("plastic", (0.028, 0.029, 0.032), 0.55)
KEYS = mat("keys", (0.01, 0.01, 0.011), 0.5)
SATIN = mat("satin", (0.011, 0.012, 0.015), 0.30, 0.0, 0.6)
PORT = mat("port", (0.002, 0.002, 0.002), 0.6)
ICE = mat("ice", (0.86, 0.92, 1.0), 0.22, trans=1.0, ior=1.28)
GLASS = mat("glass", (0.9, 0.94, 1.0), 0.03, trans=1.0, ior=1.1)


def orb_material():
    """Lit from inside: deep at the rim, clear in the middle."""
    m = mat("orb", (0.01, 0.12, 0.85), 0.16, 0.0, 1.0, BLUE, 1.0)
    t = m.node_tree
    b = t.nodes["Principled BSDF"]
    face, ramp = t.nodes.new("ShaderNodeLayerWeight"), t.nodes.new("ShaderNodeValToRGB")
    face.inputs["Blend"].default_value = 0.35
    k = (0.95 if LIT == "orb" else 0.5) if DARK else (0.62 if LIT == "orb" else 0.3)
    ramp.color_ramp.elements[0].color = (0.012 * k, 0.24 * k, 1.0 * k, 1)
    ramp.color_ramp.elements[1].color = (0.0, 0.03 * k, 0.32 * k, 1)
    t.links.new(face.outputs["Facing"], ramp.inputs["Fac"])
    t.links.new(ramp.outputs["Color"], b.inputs["Emission Color"])
    return m


# ---------------------------------------------------------------- shapes


def put(name, mesh, material, parent=None, at=(0, 0, 0)):
    o = bpy.data.objects.new(name, mesh)
    S.collection.objects.link(o)
    if material:
        mesh.materials.append(material)
    o.parent, o.location = parent, at
    return o


def prism(name, outline, h, material, bevel=0.01, seg=4, parent=None, at=(0, 0, 0)):
    """A flat outline pulled up by h, with soft edges."""
    bm = bmesh.new()
    face = bm.faces.new([bm.verts.new((x, y, 0)) for x, y in outline])
    bm.normal_update()
    if face.normal.z > 0:
        face.normal_flip()
    grown = bmesh.ops.extrude_face_region(bm, geom=[face])["geom"]
    bmesh.ops.translate(bm, vec=(0, 0, h), verts=[v for v in grown if isinstance(v, bmesh.types.BMVert)])
    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    o = put(name, mesh, material, parent, at)
    if bevel:
        b = o.modifiers.new("edge", "BEVEL")
        b.width, b.segments, b.limit_method, b.angle_limit = bevel, seg, "ANGLE", math.radians(50)
    for p in mesh.polygons:
        p.use_smooth = True
    o.modifiers.new("normal", "WEIGHTED_NORMAL").keep_sharp = False
    return o


def rounded(w, d, r, n=14):
    return [(cx + r * math.cos(math.radians(a + 90 * i / n)), cy + r * math.sin(math.radians(a + 90 * i / n)))
            for cx, cy, a in ((w / 2 - r, d / 2 - r, 0), (-w / 2 + r, d / 2 - r, 90), (-w / 2 + r, -d / 2 + r, 180), (w / 2 - r, -d / 2 + r, 270)) for i in range(n + 1)]


def box(name, w, d, h, r, material, bevel=0.01, parent=None, at=(0, 0, 0)):
    return prism(name, rounded(w, d, r), h, material, bevel, parent=parent, at=at)


def empty(name, at=(0, 0, 0), turn=0.0, parent=None):
    e = bpy.data.objects.new(name, None)
    S.collection.objects.link(e)
    e.location, e.rotation_euler, e.parent = at, (0, 0, math.radians(turn)), parent
    return e


def screen(w, h, picture, power, parent, at, crop=(0, 0, 1, 1)):
    mesh = bpy.data.meshes.new("screen")
    mesh.from_pydata([(-w / 2, 0, 0), (w / 2, 0, 0), (w / 2, 0, h), (-w / 2, 0, h)], [], [(0, 1, 2, 3)])
    a, b, c, d = crop
    for loop, uv in zip(mesh.uv_layers.new().data, ((a, b), (c, b), (c, d), (a, d))):
        loop.uv = uv
    m = mat("screen", (0.004, 0.004, 0.005), 0.12)
    tree = m.node_tree
    image = tree.nodes.new("ShaderNodeTexImage")
    image.image = bpy.data.images.load(str(picture))
    shader = tree.nodes["Principled BSDF"]
    tree.links.new(image.outputs[0], shader.inputs["Emission Color"])
    shader.inputs["Emission Strength"].default_value = power
    return put("screen", mesh, m, parent, at)


def lamp(name, parent, at):
    box("lamp", 0.05, 0.014, 0.05, 0.024, mat("lamp", (0, 0, 0), emit=BLUE, power=level(name, 0, 1.5, 60)), 0, parent, at)
    if LIT == name:  # what it says with light, on the table in front of it
        light = bpy.data.lights.new("spill", "POINT")
        light.energy, light.color, light.shadow_soft_size = 16, (0.1, 0.4, 1), 0.08
        put("spill", light, None, parent, (at[0], at[1] - 0.45, 0.32))


# ---------------------------------------------------------------- the things


def mark(at, turn, size=3.3):
    k, thick = size / 47.3, size * 0.188
    g = empty("mark", at, turn)
    outline = [((x - 27) * k, (56.3 - y) * k) for x, y in [(25.9, 9), (37.3, 9), (49.1, 35.2), (37, 35.2), (31.4, 22.8), (17.1, 55.5), (5.2, 55.5)]]
    a = prism("A", outline, thick, SATIN, size / 60, 8, g, (0, thick / 2, 0))
    a.rotation_euler = (math.radians(90), 0, 0)
    bpy.ops.mesh.primitive_uv_sphere_add(radius=7.6 * k, segments=128, ring_count=64)
    orb = bpy.context.object
    orb.data.materials.append(orb_material())
    orb.parent, orb.location = g, (25 * k, 0, 7.6 * k)
    for p in orb.data.polygons:
        p.use_smooth = True
    bpy.context.view_layer.update()
    spots["orb"] = orb.matrix_world.translation + Vector((0, 0, 7.6 * k))
    spots["mark"] = g.matrix_world @ Vector((3 * k, 0, size))
    return g


def laptop(name, at, turn, w, d, h, r, body, picture, power, opening, lid, rim, chin):
    g = empty(name, at, turn)
    box("base", w, d, h, r, body, 0.018, g)
    box("well", w * 0.86, d * 0.44, 0.012, 0.03, KEYS, 0, g, (0, d * 0.16, h - 0.006))
    cw, cd = w * 0.86 / 14, d * 0.44 / 5
    for i in range(14):
        for j in range(5):
            box("key", cw * 0.86, cd * 0.84, 0.014, 0.018, KEYS, 0.004, g, (-w * 0.43 + cw * (i + 0.5), d * 0.16 - d * 0.22 + cd * (j + 0.5), h - 0.002))
    box("pad", w * 0.40, d * 0.30, 0.004, 0.04, body, 0, g, (0, -d * 0.29, h))
    hinge = empty("hinge", (0, d / 2 - 0.03, h + 0.01), parent=g)
    hinge.rotation_euler = (math.radians(90 - opening), 0, 0)
    for part, material, tw, td, thick, y in (("lid", body, w, d, lid, lid), ("glass", PORT, w - 0.03, d - 0.03, 0.006, 0.001)):
        o = prism(part, rounded(tw, td, r), thick, material, 0.014 if part == "lid" else 0, parent=hinge, at=(0, y, d / 2))
        o.rotation_euler = (math.radians(90), 0, 0)
    screen(w - 2 * rim, d - rim - chin, picture, power, hinge, (0, -0.0065, chin))
    bpy.context.view_layer.update()
    spots[name] = hinge.matrix_world @ Vector((0, 0, d))


def mac(at, turn):
    day, night = (0, 0.62, 0.95), (0, 1.15, 2.6)
    laptop("mac", at, turn, 3.12, 2.15, 0.085, 0.13, SPACE if DARK else ALU, HERE.parent / f"app.{LANG}.{MODE}.webp", level("mac", *(night if DARK else day)), 108, 0.035, 0.06, 0.08)


def old(at, turn):
    laptop("old", at, turn, 3.2, 2.3, 0.2, 0.06, PLASTIC, HERE / "term.png", level("old", *((0, 0.7, 2.8) if DARK else (0, 0.8, 1.3))), 102, 0.085, 0.16, 0.22)


def mini(at, turn):
    g = empty("mini", at, turn)
    box("body", 1.27, 1.27, 0.5, 0.28, ALU, 0.03, g, (0, 0, 0.02))
    box("foot", 1.0, 1.0, 0.02, 0.4, PORT, 0, g)
    for x in (-0.38, -0.24):
        box("usb", 0.085, 0.012, 0.03, 0.005, PORT, 0, g, (x, -0.637, 0.2))
    lamp("mini", g, (0.40, -0.637, 0.19))
    spots["mini"] = Vector(at) + Vector((0, 0, 0.55))


def pc(at, turn):
    g = empty("pc", at, turn)
    box("body", 1.15, 1.1, 0.42, 0.10, BLACK, 0.025, g, (0, 0, 0.02))
    for x in (-0.36, -0.22):
        box("usb", 0.1, 0.012, 0.045, 0.004, PORT, 0, g, (x, -0.551, 0.18))
    lamp("pc", g, (0.40, -0.551, 0.19))
    spots["pc"] = Vector(at) + Vector((0, 0, 0.5))


def cloud(at, turn, size=1.25):
    g = empty("cloud", at, turn)
    box("ice", size, size, size, size * 0.16, ICE, size * 0.048, g, (0, 0, 0.012))
    k = size * 0.272
    box("core", k, k, k, k * 0.235, mat("core", (0.02, 0.1, 0.5), 0.3, emit=BLUE, power=level("cloud", 0.02, 0.5, 3.0 if DARK else 1.1)), 0.03, g, (0, 0, size * 0.368))
    spots["cloud"] = Vector(at) + Vector((0, 0, size + 0.05))


def tower(at, turn):
    """The old gaming PC: a case with a window, a graphics card and fans in it."""
    g, w, d, h = empty("tower", at, turn), 2.05, 0.95, 2.1
    metal = 0.05
    box("floor", w, d, metal, 0.05, BLACK, 0.012, g, (0, 0, 0.08))
    box("roof", w, d, metal, 0.05, BLACK, 0.012, g, (0, 0, h))
    box("back", w, metal, h - 0.08, 0.01, BLACK, 0, g, (0, d / 2 - metal / 2, 0.1))
    for x in (-1, 1):
        box("side", metal, d, h - 0.08, 0.01, BLACK, 0.008, g, (x * (w / 2 - metal / 2), 0, 0.1))
        box("leg", 0.16, d * 0.9, 0.08, 0.03, PORT, 0, g, (x * 0.75, 0, 0))
    box("pane", w - 0.1, 0.012, h - 0.12, 0.004, GLASS, 0, g, (0, -d / 2 + 0.02, 0.12))
    box("board", 1.3, 0.03, 1.5, 0.01, PLASTIC, 0, g, (0.1, d / 2 - 0.09, 0.42))
    box("cooler", 0.42, 0.34, 0.42, 0.04, SPACE, 0.01, g, (0.16, 0.16, 1.32))
    box("card", 1.42, 0.52, 0.26, 0.05, SPACE, 0.02, g, (0.08, 0.02, 0.74))
    ring = mat("ring", (0.01, 0.05, 0.3), 0.3, emit=BLUE, power=level("tower", 0.0, 0.35, 4))
    for r, x, z in ((0.25, -0.70, 1.72), (0.25, -0.70, 1.14), (0.25, -0.70, 0.56), (0.16, 0.16, 1.53)):
        bpy.ops.mesh.primitive_torus_add(major_radius=r, minor_radius=0.014, major_segments=96, minor_segments=12)
        o = bpy.context.object
        o.data.materials.append(ring)
        o.parent, o.rotation_euler, o.location = g, (math.radians(90), 0, 0), (x, -0.12 if r > 0.2 else -0.03, z)
        for i in range(7):
            a = i * 2 * math.pi / 7
            blade = box("blade", r * 0.72, 0.012, r * 0.42, 0.005, PLASTIC, 0, g, (x + r * 0.5 * math.cos(a), -0.06 if r > 0.2 else 0.0, z + r * 0.5 * math.sin(a)))
            blade.rotation_euler = (math.radians(28), -a, 0)
    box("bar", 1.3, 0.02, 0.018, 0.006, ring, 0, g, (0.08, -0.25, 0.86))
    spots["tower"] = Vector(at) + Vector((0, 0, h + 0.1))


def slab(name, at, turn, w, h, picture, crop, lean=74):
    """A phone or a tablet on an invisible stand."""
    g = empty(name, at, turn)
    tip = empty("tip", (0, 0, 0.02), parent=g)
    tip.rotation_euler = (math.radians(90 - lean) * -1, 0, 0)
    r = 0.17
    body = prism("body", rounded(w, h, r), 0.085, SPACE if DARK else ALU, 0.02, parent=tip, at=(0, 0.085, h / 2))
    face = prism("glass", rounded(w - 0.03, h - 0.03, r - 0.015), 0.004, PORT, 0, parent=tip, at=(0, 0.0, h / 2))
    for o in (body, face):
        o.rotation_euler = (math.radians(90), 0, 0)
    screen(w - 0.12, h - 0.14, picture, 1.4 if DARK else 0.72, tip, (0, -0.0055, 0.07), crop)
    bpy.context.view_layer.update()
    spots[name] = tip.matrix_world @ Vector((0, 0, h))


def cable(points, material, r=0.022):
    curve = bpy.data.curves.new("cable", "CURVE")
    curve.dimensions, curve.bevel_depth, curve.bevel_resolution, curve.resolution_u = "3D", r, 6, 32
    line = curve.splines.new("BEZIER")
    line.bezier_points.add(len(points) - 1)
    for p, at in zip(line.bezier_points, points):
        p.co = (*at, r)
        p.handle_left_type = p.handle_right_type = "AUTO"
    return put("cable", curve, material)


def hub(at):
    """The mark on a round base, with the four extensions docked in front."""
    g = empty("hub", at)
    R = 2.05
    disc = [(R * math.cos(math.radians(a)), R * math.sin(math.radians(a))) for a in range(0, 360, 3)]
    prism("plinth", disc, 0.24, SATIN, 0.03, 6, g, (0, 0, 0.05))
    glow = [(x * 0.985, y * 0.985) for x, y in disc]
    prism("glow", glow, 0.05, mat("glow", (0.01, 0.05, 0.3), emit=BLUE, power=5.0 if DARK else 2.2), 0, parent=g)
    bpy.context.view_layer.update()
    mark((at[0] - 0.12, at[1] + 0.35, 0.29), -8, 2.25)
    for i, name in enumerate(("skill", "mcp", "plugin", "hook")):
        x = -1.02 + i * 0.68
        y = -math.sqrt(R * R - x * x) - 0.02
        t = empty(name, (x, y + 0.34, 0.29), math.degrees(math.atan2(x, -y)) * 0.55, g)
        box("tile", 0.50, 0.50, 0.11, 0.11, ALU, 0.022, t)
        box("pin", 0.13, 0.13, 0.012, 0.03, mat("pin", (0, 0, 0), emit=BLUE, power=7.0 if DARK else 3.0), 0, t, (0, 0, 0.108))
        bpy.context.view_layer.update()
        spots[name] = t.matrix_world @ Vector((0, -0.1, 0.1))


# ---------------------------------------------------------------- what stands where

cam = dict(at=(0, -27, 4.6), to=(0, 0, 2.95), lens=70, size=(1920, 1200), stop=0.9, near=(0, -0.8, 1))

if VIEW == "wide":
    mark((-0.1, 0.5, 0), -12)
    mac((-3.35, -0.5, 0), 17)
    old((4.0, 0.4, 0), -21)
    mini((0.30, -2.35, 0), -16)
    pc((6.0, -1.1, 0), -24)
    cloud((-6.05, 0.6, 0), 24)
elif VIEW == "tall":
    mark((-0.55, 2.9, 0), -12)
    mac((-1.75, 0.2, 0), 16)
    old((2.05, 1.5, 0), -22)
    mini((0.55, -2.3, 0), -18)
    pc((2.45, -1.7, 0), -24)
    cloud((-1.75, -3.1, 0), 20, 1.15)
    cam.update(at=(0, -27, 7.6), to=(0.0, 0, 2.3), lens=118, size=(1080, 1200))
elif VIEW in ("hub", "hub-tall"):
    phone, web = HERE.parent / f"app-phone.{LANG}.webp", HERE.parent / f"app.{LANG}.{MODE}.webp"
    wire = mat("wire", (0.01, 0.05, 0.3), emit=BLUE, power=6.0 if DARK else 2.6)
    voice = mat("voice", (0.3, 0.3, 0.3) if DARK else (0.25, 0.26, 0.28), 0.5, emit=(0.8, 0.9, 1), power=0.5 if DARK else 0)
    if VIEW == "hub-tall":
        hub((0, 0, 0))
        slab("phone", (-1.65, -4.9, 0), 10, 0.98, 2.0, phone, (0, 0, 1, 1))
        slab("tablet", (0.85, -4.9, 0), -8, 2.7, 1.8, web, (0, 0, 1, 1))
        mac((-1.75, 6.0, 0), 8)
        old((1.95, 6.3, 0), -10)
        mini((-2.5, 2.9, 0), 10)
        pc((1.25, 3.55, 0), -8)
        cloud((3.05, 2.1, 0), -14, 1.15)
        for line in ([(-0.9, 1.75), (-1.3, 3.1), (-1.6, 5.2)], [(0.35, 1.95), (0.25, 3.6), (1.0, 5.5)], [(-1.65, 1.1), (-2.2, 1.6), (-2.45, 2.4)], [(0.9, 1.75), (1.1, 2.4), (1.2, 3.1)], [(1.85, 0.75), (2.4, 1.1), (2.9, 1.6)]):
            cable(line, wire)
        for line in ([(-1.65, -4.7), (-1.5, -3.3), (-1.05, -1.75)], [(0.85, -4.7), (0.95, -3.3), (0.85, -1.85)]):
            cable(line, voice, 0.016)
        cam.update(at=(0, -26, 18.5), to=(0, 0.75, 0.45), lens=120, size=(1080, 1380), stop=2.5, near=(0, 0, 1))
    else:
        hub((-1.5, 0, 0))
        slab("phone", (-5.75, -1.9, 0), 18, 0.98, 2.0, phone, (0, 0, 1, 1))
        slab("tablet", (-5.9, 1.6, 0), 14, 2.7, 1.8, web, (0, 0, 1, 1))
        mac((3.15, 2.9, 0), -8)
        old((6.9, 2.6, 0), -18)
        mini((2.5, -0.1, 0), -12)
        pc((4.75, -0.75, 0), -14)
        cloud((6.75, -1.5, 0), -16, 1.15)
        for line in ([(0.0, 1.35), (1.3, 1.75), (2.6, 2.2)], [(0.35, 0.8), (2.6, 1.15), (4.6, 0.95), (6.4, 1.8)], [(0.5, 0.05), (1.2, 0.0), (2.2, -0.1)], [(0.3, -0.95), (1.8, -1.45), (3.4, -1.3), (4.5, -0.9)], [(-0.3, -1.6), (1.6, -2.55), (4.4, -2.5), (6.5, -1.7)]):
            cable(line, wire)
        for line in ([(-5.7, -1.75), (-4.6, -1.75), (-3.2, -1.05)], [(-5.8, 1.7), (-4.5, 1.25), (-3.35, 0.75)]):
            cable(line, voice, 0.016)
        cam.update(at=(0, -26, 14.5), to=(0.55, 1.35, 0.45), lens=65, size=(1920, 1000), stop=2.5, near=(0, 0, 1))
elif VIEW == "orb":
    mark((0, 0, 0), -14)
    cam.update(at=(2.0, -10.5, 1.15), to=(0.62, 0, 0.92), lens=80, size=(1920, 1080), stop=0.55, near=tuple(spots["orb"] - Vector((0, 0.5, 0.5))))
elif VIEW == "lamp":
    mini((0, 0, 0), -14)
    mac((-3.6, 4.2, 0), 16)
    mark((3.1, 5.2, 0), -12)
    cam.update(at=(0.5, -9.0, 1.5), to=(0.0, 0, 0.78), lens=62, size=(1920, 1080), stop=0.5, near=(0.3, -0.6, 0.3))
elif VIEW in ALONE:
    turn, wide = {"mac": (14, 5.0), "old": (-14, 5.2), "mini": (-16, 3.0), "pc": (-18, 3.0), "cloud": (20, 3.4), "tower": (-16, 4.6)}[VIEW]
    globals()[VIEW]((0, 0, 0), turn)
    tip = {"mac": 1.02, "old": 1.1, "mini": 0.3, "pc": 0.28, "cloud": 0.62, "tower": 1.05}[VIEW]
    cam.update(at=(0, -27, 5.6), to=(0, 0, tip), lens=36 * 27.5 / wide, size=(720, 540), stop=4, near=(0, 0, 0.5))
else:
    raise SystemExit(f"no view {VIEW}")

# ---------------------------------------------------------------- the room: a floor that turns into the wall

profile = [(-40, 0), (9, 0)] + [(9 + 9 * math.sin(math.radians(a)), 9 - 9 * math.cos(math.radians(a))) for a in range(4, 91, 4)] + [(18, 40)]
if VIEW.startswith("hub"):
    profile = [(y * 1.0 if y <= 9 else y + 30, z) for y, z in profile]
mesh = bpy.data.meshes.new("room")
mesh.from_pydata([(x, y, z) for y, z in profile for x in (-60, 60)], [], [(2 * i, 2 * i + 1, 2 * i + 3, 2 * i + 2) for i in range(len(profile) - 1)])
for p in mesh.polygons:
    p.use_smooth = True
put("room", mesh, mat("room", (0.0085, 0.0095, 0.012) if DARK else (0.80, 0.81, 0.82), 0.30 if DARK else 0.55))
S.world = bpy.data.worlds.new("world")
S.world.use_nodes = True
air = S.world.node_tree.nodes["Background"]
air.inputs[0].default_value = (0.010, 0.012, 0.016, 1) if DARK else (0.86, 0.88, 0.91, 1)
air.inputs[1].default_value = 0.6 if DARK else 0.62

things = bpy.data.collections.new("things")
for o in S.objects:
    if o.type == "MESH" and not o.name.startswith(("room", "screen", "glass")):
        things.objects.link(o)


def area(at, to, w, h, power, col=(1, 1, 1), only=False):
    light = bpy.data.lights.new("light", "AREA")
    light.shape, light.size, light.size_y, light.energy, light.color = "RECTANGLE", w, h, power, col
    o = put("light", light, None, at=at)
    o.rotation_euler = (Vector(to) - Vector(at)).to_track_quat("-Z", "Y").to_euler()
    o.visible_camera = False
    if only:  # shines on the things, not on the floor or the screens
        o.light_linking.receiver_collection = things


if DARK:
    steep = VIEW == "tall" or VIEW.startswith("hub")  # from above the floor would mirror the lights themselves
    area((1, 7.5, 6.5), (0, 0, 0.8), 9, 1.6, 620, (0.93, 0.96, 1), only=steep)
    area((-7.5, 1.5, 3.2), (0, 0, 1), 0.9, 5, 260, (1, 0.97, 0.93), only=True)
    area((7, -1, 4.2), (1, 0, 0.8), 1.2, 4, 120, (0.9, 0.95, 1), only=steep)
    area((0, -3, 9), (0, 0, 0), 7, 4, 150)
    if steep:
        area((0, 20, 26), (0, 2, 0), 40, 24, 900, (0.8, 0.88, 1))
    area((-9, -16, 12), (0, 0, 1.5), 9, 5, 5200, (0.9, 0.94, 1), only=True)
    area((9, -14, 3), (0, 0, 1.5), 3, 6, 260, (0.8, 0.88, 1), only=True)
else:
    area((-5, 4, 8), (0, 0, 0.6), 5, 5, 900, (1, 0.98, 0.95))
    area((7, -2, 5), (0, 0, 0.8), 2, 5, 160, (0.93, 0.96, 1))
    area((0, 3, 13), (0, 17, 9), 16, 4, 1500)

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
C.max_bounces, C.transmission_bounces, C.sample_clamp_indirect = 10, 10, 6
S.render.resolution_x, S.render.resolution_y = cam["size"]
S.view_settings.view_transform, S.view_settings.exposure = "Khronos PBR Neutral", 0.25 if DARK else 0.52
WEB = OUT.endswith(".webp")
S.render.image_settings.file_format, S.render.image_settings.quality = "WEBP" if WEB else "PNG", 88
S.render.filepath = str(Path(OUT).resolve())
bpy.context.view_layer.update()
seen = {name: world_to_camera_view(S, S.camera, at) for name, at in spots.items()}
if not WEB:
    Path(OUT).with_suffix(".json").write_text(json.dumps({name: [round(p.x, 4), round(1 - p.y, 4)] for name, p in seen.items()}))
bpy.ops.render.render(write_still=True)
