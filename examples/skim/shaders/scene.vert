#version 450
layout(set = 1, binding = 0) uniform View {
  mat4 to_screen;
  mat4 to_sun;
};
layout(location = 0) in vec3 at;
layout(location = 1) in vec3 normal;
layout(location = 2) in vec3 place;
layout(location = 3) in vec3 size;
layout(location = 4) in vec3 color;
layout(location = 5) in vec3 turn;  // about y, about z, and how much it shines itself
layout(location = 0) out vec3 world;
layout(location = 1) out vec3 side;
layout(location = 2) out vec3 tint;
layout(location = 3) out float glow;
layout(location = 4) out vec4 sun;

vec3 turned(vec3 p, vec3 t) {
  float cz = cos(t.y), sz = sin(t.y), cy = cos(t.x), sy = sin(t.x);
  p = vec3(cz * p.x - sz * p.y, sz * p.x + cz * p.y, p.z);
  return vec3(cy * p.x + sy * p.z, p.y, cy * p.z - sy * p.x);
}

void main() {
  world = turned(at * size, turn) + place;
  side = turned(normal, turn);
  tint = color;
  glow = turn.z;
  gl_Position = to_screen * vec4(world, 1);
  sun = to_sun * vec4(world, 1);
}
