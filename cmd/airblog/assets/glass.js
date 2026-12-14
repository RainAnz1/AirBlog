// The feature is the only refracting surface over a detailed backdrop.
// Sample that one local image, never take a screenshot of the page or its text.
(() => {
  const image = document.querySelector('.landscape')
  const pane = document.querySelector('.feature-body')
  if (!pane || !image || !window.ResizeObserver) return

  const solid = matchMedia('(prefers-reduced-transparency: reduce), (forced-colors: active)')
  if (solid.matches) return
  const canvas = document.createElement('canvas')
  canvas.setAttribute('aria-hidden', 'true')
  const gl = canvas.getContext('webgl2', {antialias: false, depth: false, powerPreference: 'low-power'})
  if (!gl) return // CSS keeps the blurred, tinted backing.

  const program = gl.createProgram()
  function shader(type, source) {
    const part = gl.createShader(type)
    gl.shaderSource(part, source)
    gl.compileShader(part)
    gl.attachShader(program, part)
    gl.deleteShader(part)
  }
  shader(gl.VERTEX_SHADER, `#version 300 es
    void main() {
      vec2 xy = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
      gl_Position = vec4(xy * 2.0 - 1.0, 0.0, 1.0);
    }`)
  shader(gl.FRAGMENT_SHADER, `#version 300 es
    precision highp float;
    uniform sampler2D scene;
    uniform vec2 size, origin, photo;
    uniform float ratio, radius;
    out vec4 pixel;

    void main() {
      vec2 p = gl_FragCoord.xy / ratio;
      p.y = size.y - p.y;
      // Signed distance and normal of the rounded lip, in CSS pixels.
      vec2 centered = p - size * 0.5;
      vec2 q = abs(centered) - size * 0.5 + radius;
      vec2 arc = max(q, 0.0);
      float depth = radius - length(arc) - min(max(q.x, q.y), 0.0);
      vec2 normal = sign(centered) * arc / max(length(arc), 0.001);
      float rim = 1.0 - smoothstep(0.0, 15.0, depth);
      vec2 bent = p - normal * rim * rim * 22.0 - centered * 0.018;
      vec2 uv = (origin + bent) / photo;
      float level = log2(float(textureSize(scene, 0).x) / photo.x) + 3.6;
      vec2 delta = (1.0 - rim) * 6.0 / photo;
      float lod = max(0.0, level - 3.4 * rim);
      vec3 color = (textureLod(scene, uv + delta, lod).rgb
                  + textureLod(scene, uv - delta, lod).rgb
                  + textureLod(scene, uv + vec2(delta.x, -delta.y), lod).rgb
                  + textureLod(scene, uv + vec2(-delta.x, delta.y), lod).rgb) * 0.25;
      float light = dot(normal, vec2(-0.48, -0.88));
      color += rim * (0.06 + 0.09 * light);
      color += pow(abs(light), 5.0) * (1.0 - smoothstep(0.0, 2.0, depth)) * 0.38;
      pixel = vec4(color, 1.0);
    }`)
  gl.linkProgram(program)
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) return
  gl.useProgram(program)

  const uniform = key => gl.getUniformLocation(program, key)
  function draw() {
    const box = pane.getBoundingClientRect()
    const background = image.getBoundingClientRect()
    if (!box.width || !background.width || gl.isContextLost()) return
    const ratio = Math.min(devicePixelRatio, 2)
    canvas.width = Math.round(box.width * ratio)
    canvas.height = Math.round(box.height * ratio)
    gl.viewport(0, 0, canvas.width, canvas.height)
    gl.uniform1f(uniform('ratio'), ratio)
    gl.uniform1f(uniform('radius'), parseFloat(getComputedStyle(pane).borderRadius))
    gl.uniform2f(uniform('size'), box.width, box.height)
    gl.uniform2f(uniform('photo'), background.width, background.height)
    gl.uniform2f(uniform('origin'), box.left - background.left, box.top - background.top)
    gl.drawArrays(gl.TRIANGLES, 0, 3)
  }

  function mount() {
    if (!image.naturalWidth || gl.isContextLost()) return
    gl.bindTexture(gl.TEXTURE_2D, gl.createTexture())
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, image)
    gl.generateMipmap(gl.TEXTURE_2D)
    if (gl.getError() !== gl.NO_ERROR) return
    pane.prepend(canvas)
    // No animation loop. Only resize/reflow changes the source coordinates.
    const observer = new ResizeObserver(draw)
    observer.observe(pane)
    observer.observe(image.parentElement)
    canvas.addEventListener('webglcontextlost', () => {
      observer.disconnect()
      canvas.remove()
    })
  }
  if (image.complete) mount()
  else image.addEventListener('load', mount, {once: true})
})()
