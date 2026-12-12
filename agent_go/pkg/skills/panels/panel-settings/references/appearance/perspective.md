# Perspective grid

Use this script as `background_script.code` at 15 fps. Preview it first in
both modes. The app handles visibility and reduced motion. Keep the script
self-contained. Use the current accent and working colors where available.

```js
// Perspective grid. App supplies the render loop and pauses it when hidden.
let phase = 0;
function render({canvas,width,height,colors,working,reducedMotion,delta}) {
  const ctx = canvas.getContext('2d');
  if (!ctx || !width || !height) return;
  ctx.clearRect(0,0,width,height);
  if (!reducedMotion) phase = (phase + Math.min(delta || 0,0.1)*(working ? 0.6 : 0.16)) % 24;
  const t = reducedMotion ? 0 : phase;
  const step = Math.max(width,height)/17;
  const angle = -0.65 + 0.07*Math.sin(t*Math.PI/12);
  const c = Math.cos(angle), s = Math.sin(angle);
  ctx.save();
  ctx.translate(width*0.5,height*0.5);
  ctx.scale(step,step*0.55);
  ctx.rotate(angle);
  ctx.lineWidth = 0.019;
  ctx.strokeStyle = (working ? colors.working : colors.accent) || '#4889e8';
  ctx.globalAlpha = working ? 0.21 : 0.11;
  ctx.beginPath();
  for(let n=-24;n<=24;n++){
    ctx.moveTo(n,-24);ctx.lineTo(n,24);
    ctx.moveTo(-24,n);ctx.lineTo(24,n);
  }
  ctx.stroke();
  ctx.globalAlpha = working ? 0.48 : 0.28;
  ctx.lineWidth = 0.038;
  ctx.beginPath();
  for(let i=0;i<18;i++){
    const x=(i*7+t*2)%24-12,y=i*2-17;
    if(Math.abs(x*c-y*s)<3 && Math.abs(x*s+y*c)<6) continue;
    ctx.moveTo(x,y);ctx.lineTo(x+1.5,y);
  }
  ctx.stroke();
  ctx.restore();
}
```
