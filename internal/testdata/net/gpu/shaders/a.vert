#version 450
layout(set = 1, binding = 0) uniform Size { vec4 size; };
layout(location = 0) in vec2 at;
layout(location = 1) in vec4 color;
layout(location = 2) in vec2 place;
layout(location = 0) out vec4 tint;
layout(location = 1) out vec2 uv;
void main() {
  gl_Position = vec4(at * size.xy + place, 0.5, 1);
  tint = color;
  uv = at;
}
