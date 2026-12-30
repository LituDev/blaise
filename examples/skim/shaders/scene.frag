#version 450
layout(set = 3, binding = 0) uniform Light {
  vec4 from;
  vec4 sky;
  vec4 eye;
};
layout(set = 2, binding = 0) uniform sampler2DShadow shade;
layout(location = 0) in vec3 world;
layout(location = 1) in vec3 side;
layout(location = 2) in vec3 tint;
layout(location = 3) in float glow;
layout(location = 4) in vec4 sun;
layout(location = 0) out vec4 seen;

void main() {
  vec3 color = tint;
  vec2 g = world.xz / 8;
  vec2 d = abs(fract(g - 0.5) - 0.5) / fwidth(g);
  if (glow < 0) color += vec3(0.05, 0.35, 0.45) * (1 - min(min(d.x, d.y), 1.0));
  float lit = max(dot(normalize(side), from.xyz), 0.0);
  vec3 p = sun.xyz / sun.w;
  vec2 at = vec2(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
  if (all(greaterThan(at, vec2(0))) && all(lessThan(at, vec2(1))) && p.z < 1) {
    float open = 0;
    for (int y = -1; y <= 1; y++)
      for (int x = -1; x <= 1; x++)
        open += textureLod(shade, vec3(at + vec2(x, y) / 2048.0, p.z), 0);
    lit *= open / 9;
  }
  vec3 c = mix(color * (0.35 + 0.75 * lit), color, max(glow, 0.0));
  float away = distance(world, eye.xyz) / eye.w;
  seen = vec4(mix(sky.rgb, c, exp(-away * away)), 1);
}
