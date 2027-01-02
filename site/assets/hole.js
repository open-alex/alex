"use strict";
/* A black hole, drawn by following each ray of light as it bends. Nothing here is a picture.
   window.hole = { at(): {x, y, r}, pulse() } tells the page where it is on screen. */
(() => {
  const canvas = document.getElementById("hole");
  const still = matchMedia("(prefers-reduced-motion: reduce)");
  const FRAG = `
precision highp float;
uniform vec2 size, mid; uniform float unit, now, beat;
float hash(vec2 p){ p=fract(p*vec2(123.34,456.21)); p+=dot(p,p+45.32); return fract(p.x*p.y); }
// noise that closes after "turn" cells, so that the disc has no seam
float cell(vec2 p,float turn){ vec2 i=floor(p),f=fract(p); f=f*f*(3.-2.*f); float a=mod(i.x,turn),b=mod(i.x+1.,turn);
  return mix(mix(hash(vec2(a,i.y)),hash(vec2(b,i.y)),f.x),mix(hash(vec2(a,i.y+1.)),hash(vec2(b,i.y+1.)),f.x),f.y); }
float gas(float r,float a){ // long streaks, wound up by the faster turning inside. Two layers take turns, so it never winds up for good
  float s=0., speed=2.6*pow(r,-1.5);
  for(int k=0;k<2;k++){ float u=fract(now/16.+float(k)*.5), w=1.-abs(2.*u-1.), x=(a+speed*(u-.5)*16.)/6.2831853;
    float n=.56*cell(vec2(x*8.,r*3.1+float(k)*17.),8.)+.29*cell(vec2(x*22.,r*9.+float(k)*9.),22.)+.15*cell(vec2(x*40.,r*15.),40.); s+=w*n; }
  return s; }
vec3 heat(float t){ return t<.5 ? mix(vec3(1.,.93,.80),vec3(1.,.52,.18),t*2.) : mix(vec3(1.,.52,.18),vec3(.62,.20,.36),(t-.5)*2.); }
void main(){
  vec2 uv=(gl_FragCoord.xy-mid)/unit; float roll=-.23, c=cos(roll), s=sin(roll); uv=mat2(c,s,-s,c)*uv;
  float lift=.155; vec3 eye=vec3(0.,sin(lift),-cos(lift))*15., ahead=-normalize(eye), side=vec3(1.,0.,0.), up=cross(ahead,side);
  vec3 v=normalize(ahead*5.77+side*uv.x+up*uv.y), p=eye, h=cross(p,v); float h2=dot(h,h), lost=0., turn=0.; vec3 light=vec3(0.); float near=99.;
  bool far=h2>112.; // passes too far out to meet the disc or to bend noticeably
  p+=v*(length(eye)-10.5);
  for(int i=0;i<120;i++){ if(far) break;
    float r=length(p); near=min(near,r); if(r<1.){ lost=1.; break; } if(r>11.5&&dot(p,v)>0.) break;
    float d=clamp(.1*r,.035,.7); v-=1.5*h2*p/pow(r,5.)*d; vec3 q=p+v*d;
    if(p.y*q.y<0.){ turn+=1.; vec3 x=mix(p,q,p.y/(p.y-q.y)); float R=length(x.xz);
      if(R>2.25&&R<9.2){ float t=(R-2.25)/6.95, a=atan(x.z,x.x), g=gas(R,a);
        float body=smoothstep(0.,.05,t)*pow(1.-t,2.1), thick=body*smoothstep(.28,.78,g)*1.7;
        vec3 way=normalize(vec3(-x.z,0.,x.x)); float side2=1.+.52*dot(way,normalize(v))*pow(R/2.25,-.5)*-1.; // the side that comes at us is brighter
        vec3 col=heat(clamp(t*1.5,0.,1.)); col=mix(col,vec3(.28,.42,1.),smoothstep(.5,1.,t)*.75);
        if(turn>2.5) break; thick*=turn>1.5?smoothstep(1.52,1.75,near):1.; // light that goes round is a ring too thin for pixels
        light+=col*thick*pow(side2,3.)*(1.75+beat*1.1)*(1.-lost); lost=min(1.,lost+thick*.55); } }
    p=q; if(lost>.99) break; }
  if(lost<.98){ vec3 w=normalize(v); vec2 sky=vec2(atan(w.x,w.z),asin(clamp(w.y,-1.,1.)))*58.; vec2 g=floor(sky); float n=hash(g);
    if(n>.955){ vec2 o=fract(sky)-.5-(vec2(hash(g+3.1),hash(g+7.7))-.5)*.6; light+=(1.-lost)*vec3(.86,.92,1.)*smoothstep(.10,.0,length(o))*(n-.955)*17.*(.75+.25*sin(now*.9+n*900.)); }
    light+=(1.-lost)*vec3(1.,.52,.20)*.055*exp(-max(0.,near-1.5)*.62)*(1.+beat*2.); }
  light=1.-exp(-light*1.05); light+=vec3(.0196,.0275,.0431)*(1.-step(near,1.02));
  gl_FragColor=vec4(pow(light,vec3(.92))+(hash(gl_FragCoord.xy+now)-.5)/255.,1.);
}`;
  const place = { x: 0, y: 0, r: 0 };
  let beat = 0, fine = Math.min(devicePixelRatio || 1, 1.5), draw = () => {};
  window.hole = { at: () => place, pulse: () => { beat = 1; } };

  const layout = () => {
    const w = canvas.clientWidth, h = canvas.clientHeight, wide = w > 900;
    place.x = wide ? w * 0.7 : w * 0.5;
    place.y = wide ? h * 0.47 : h * 0.66;
    place.r = wide ? Math.min(h * 0.135, w * 0.071) : Math.min(w * 0.14, h * 0.085);
    for (const k of ["x", "y", "r"]) canvas.parentElement.style.setProperty("--" + k, place[k] + "px");
    canvas.width = Math.round(w * fine); canvas.height = Math.round(h * fine);
  };
  const gl = canvas.getContext("webgl", { antialias: false, alpha: false, powerPreference: "high-performance" });
  const made = gl && (() => {
    const program = gl.createProgram();
    for (const [kind, text] of [[gl.VERTEX_SHADER, "attribute vec2 p;void main(){gl_Position=vec4(p,0.,1.);}"], [gl.FRAGMENT_SHADER, FRAG]]) {
      const part = gl.createShader(kind); gl.shaderSource(part, text); gl.compileShader(part);
      if (!gl.getShaderParameter(part, gl.COMPILE_STATUS)) { console.error(gl.getShaderInfoLog(part)); return null; }
      gl.attachShader(program, part);
    }
    gl.linkProgram(program);
    return gl.getProgramParameter(program, gl.LINK_STATUS) ? program : null;
  })();
  layout();
  if (!made) { document.body.classList.add("flat"); addEventListener("resize", layout); return; } // the page then shows a plain ring
  gl.useProgram(made);
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
  gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW);
  gl.enableVertexAttribArray(0); gl.bindAttribLocation(made, 0, "p"); gl.vertexAttribPointer(gl.getAttribLocation(made, "p"), 2, gl.FLOAT, false, 0, 0);
  const at = Object.fromEntries(["size", "mid", "unit", "now", "beat"].map((name) => [name, gl.getUniformLocation(made, name)]));
  const SHADOW = 2.6; // how wide the dark part looks, in units of its radius, bent light included
  draw = (time) => {
    gl.viewport(0, 0, canvas.width, canvas.height);
    gl.uniform2f(at.mid, place.x * fine, canvas.height - place.y * fine);
    gl.uniform1f(at.unit, (place.r * fine) / (SHADOW * 5.77 / 15));
    gl.uniform1f(at.now, time / 1000 + 20); gl.uniform1f(at.beat, beat);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  };
  const pixel = new Uint8Array(4);
  let seen = true, drawn = 0, frame = 0;
  const loop = (time) => {
    frame = 0;
    if (!seen || document.hidden) return;
    // A weak GPU gets fewer pixels instead of fewer pictures. Time the drawing itself: the pace of the frames also depends on the rest of the page.
    if (++drawn === 6 || drawn % 240 === 0) {
      const from = performance.now(); draw(time); gl.readPixels(0, 0, 1, 1, gl.RGBA, gl.UNSIGNED_BYTE, pixel);
      const cost = performance.now() - from;
      if (cost > 9 && fine > 0.5) { fine = Math.max(0.5, fine * Math.max(0.6, Math.sqrt(8 / cost))); layout(); }
    }
    beat *= 0.94;
    draw(time);
    if (!still.matches) frame = requestAnimationFrame(loop);
  };
  const wake = () => { if (!frame) frame = requestAnimationFrame(loop); };
  new IntersectionObserver(([e]) => { seen = e.isIntersecting; if (seen) wake(); }).observe(canvas);
  document.addEventListener("visibilitychange", wake);
  still.addEventListener("change", wake);
  addEventListener("resize", () => { layout(); wake(); });
  canvas.addEventListener("webglcontextlost", (e) => { e.preventDefault(); seen = false; document.body.classList.add("flat"); });
  wake();
})();
