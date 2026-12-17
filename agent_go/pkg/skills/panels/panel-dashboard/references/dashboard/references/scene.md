# Interactive 3D pages

Choose a renderer for the task. Use projection on Canvas for small models,
WebGL for meshes and lighting, or a compatible browser library. Check the
dashboard catalog before importing a package. Bundle permitted browser
sources using relative imports when the runtime lacks a module. Keep the
license and version. Never assume an npm installer, CDN or network access.
Artifacts need one self-contained HTML document with inline code and embedded
assets. Keep live data in dashboards. Never embed private data in shared art.

## Compose a readable scene

For motion dashboards, prefer 3D when position, shape or movement through space carries meaning. For a warehouse layout, frame the whole floor first, highlight the selected bay and keep the aisle labels anchored as the camera moves. Give the reader a way back to the overview. For stock by shelf, use the recorded bay and level to place each highlight. Keep counts in a flat overlay so perspective cannot distort the comparison.

Fit the subject to the available viewport on resize, with space for controls. Keep the horizon stable and avoid moving the camera and the subject together unless needed. Use a key light and soft fill for solid meshes. Check silhouettes against each designed background. Keep labels in a readable overlay and hide overlapping secondary labels before shrinking type.

For Three.js or raw WebGL, size the drawing buffer to the displayed area and limit pixel density when needed. Reuse geometry and materials. Redraw after resize, selection and each seek, even while paused. Check the canvas itself in captured frames. A working toolbar can sit over a blank scene.

## Camera and controls

This working starter draws a selectable layout. In an Artifact use the
markup and script directly. In a TSX dashboard, move the function into a
relative module, mount it from an effect with element refs and return its
cleanup. Pass validated rows from the dashboard. Keep the camera when
refreshing. Each row has a stable label and finite x, y, z coordinates in
world units. Fit large coordinates to the view first.

```html
<div style="height:clamp(240px,50vh,640px)">
  <canvas style="width:100%;height:100%;touch-action:pan-y" aria-label="Location map"></canvas>
</div>
<label>Location <select></select></label>
<button type="button">Reset view</button>
<script>
function mountScene(canvas, select, reset, rows) {
  const ctx = canvas.getContext("2d");
  let angle = -.64, pitch = .56, drag;
  let points = [];
  function draw() {
    if (!ctx) return; // The list stays usable.
    const w = canvas.clientWidth, h = canvas.clientHeight;
    if (!w || !h) return;
    const d = Math.min(devicePixelRatio, 2);
    const scale = Math.min(w, h) / 12;
    if (canvas.width !== Math.round(w*d)) canvas.width = Math.round(w*d);
    if (canvas.height !== Math.round(h*d)) canvas.height = Math.round(h*d);
    ctx.setTransform(d,0,0,d,0,0);
    ctx.clearRect(0,0,w,h);
    const c = Math.cos(angle), s = Math.sin(angle);
    const a = Math.sin(pitch), b = Math.cos(pitch);
    points = rows.map(({x,y,z,label}, i) => {
      const depth = x*s+y*c;
      return {i,label, u:w/2+scale*(x*c-y*s), v:h/2+scale*(depth*a-z*b),
              depth:depth*b+z*a};
    }).sort((p,q)=>p.depth-q.depth);
    ctx.font = "14px system-ui";
    for (const p of points) {
      ctx.fillStyle = p.i === select.selectedIndex ? "#225edd" : "#37465b";
      ctx.fillRect(p.u-22,p.v-14,44,28);
      ctx.fillStyle = "white";
      ctx.textAlign = "center";
      ctx.fillText(p.label,p.u,p.v+5,40);
    }
  }
  function setRows(next) {
    const selected = select.value;
    rows = next;
    select.replaceChildren(...rows.map(r => new Option(r.label,r.label)));
    if (rows.some(r => r.label === selected)) select.value = selected;
    draw();
  }
  setRows(rows);
  select.onchange = draw;
  reset.onclick = () => { angle = -.64; pitch = .56; draw() };
  canvas.onpointerdown = e => {
    canvas.setPointerCapture(e.pointerId);
    drag = {x:e.clientX,angle};
  };
  canvas.onpointermove = e => {
    if (drag) { angle = drag.angle+(e.clientX-drag.x)*.01; draw() }
  };
  canvas.onpointerup = e => {
    if (drag && Math.abs(e.clientX-drag.x)<5) {
      const hit = [...points].reverse().find(p =>
        Math.abs(p.u-e.offsetX)<=22 && Math.abs(p.v-e.offsetY)<=14);
      if (hit) { select.selectedIndex = hit.i; draw() }
    }
    drag = null;
  };
  canvas.onpointercancel = () => { drag = null };
  const observer = new ResizeObserver(draw);
  observer.observe(canvas);
  return {
    setRows,
    seek(progress) {
      angle = -.88 + 1.84*progress;
      pitch = .68 - .36*Math.sin(Math.PI*progress);
      draw();
    },
    destroy() {
      observer.disconnect();
      canvas.onpointerdown = canvas.onpointermove = null;
      canvas.onpointerup = canvas.onpointercancel = null;
      select.onchange = reset.onclick = null;
    }
  };
}
const scene = mountScene(document.querySelector("canvas"),
  document.querySelector("select"), document.querySelector("button"),
  [{label:"A1",x:-3,y:-2,z:0},{label:"B2",x:2,y:2,z:1},
   {label:"C3",x:1,y:-2,z:2}]);
</script>
```

## Motion dashboards only

Read [motion](motion-guide.md) for controls and export. Give the player to
MotionControls or wire the requested controls to the player. Use the same
scene for capture and playback. Never advance camera position by frame count.

```js
window.report.ready(() => {
  const {motion} = window.report;
  const player = motion.create({
    id: "location-tour", duration: 10,
    render: ({progress}) => scene.seek(progress)
  });
});
```

Choose an accessible table or list for data and a still view for unsupported
graphics. Check narrow and wide layouts, selection, resize and reset. Pause
ambient motion when hidden and respect reduced motion. For WebGL, test context
loss, release resources on unmount and compare an actual exported frame with
preview before claiming video works.
