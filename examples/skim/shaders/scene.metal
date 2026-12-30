#include <metal_stdlib>
using namespace metal;

struct View {
  float4x4 to_screen;
  float4x4 to_sun;
};

struct Light {
  float4 sun;  // where it shines from
  float4 sky;
  float4 eye;
};

struct In {
  float3 at [[attribute(0)]];
  float3 normal [[attribute(1)]];
  float3 place [[attribute(2)]];
  float3 size [[attribute(3)]];
  float3 color [[attribute(4)]];
  float3 turn [[attribute(5)]];  // about y, about z, and how much it shines itself
};

struct Mid {
  float4 screen [[position]];
  float3 world;
  float3 normal;
  float3 color;
  float glow;
  float4 sun;
};

static float3 turned(float3 p, float3 t) {
  float cz = cos(t.y), sz = sin(t.y), cy = cos(t.x), sy = sin(t.x);
  p = float3(cz * p.x - sz * p.y, sz * p.x + cz * p.y, p.z);
  return float3(cy * p.x + sy * p.z, p.y, cy * p.z - sy * p.x);
}

vertex Mid vertex_main(In in [[stage_in]], constant View& view [[buffer(0)]]) {
  Mid out;
  out.world = turned(in.at * in.size, in.turn) + in.place;
  out.normal = turned(in.normal, in.turn);
  out.color = in.color;
  out.glow = in.turn.z;
  out.screen = view.to_screen * float4(out.world, 1);
  out.sun = view.to_sun * float4(out.world, 1);
  return out;
}

fragment float4 fragment_main(Mid in [[stage_in]], constant Light& light [[buffer(0)]],
                              depth2d<float> shade [[texture(0)]], sampler s [[sampler(0)]]) {
  float3 color = in.color;
  if (in.glow < 0) {
    // The ground has a grid of lines, as wide on the screen near and far.
    float2 g = in.world.xz / 8;
    float2 d = abs(fract(g - 0.5) - 0.5) / fwidth(g);
    color += float3(0.05, 0.35, 0.45) * (1 - min(min(d.x, d.y), 1.0));
  }
  float lit = max(dot(normalize(in.normal), light.sun.xyz), 0.0);
  float3 p = in.sun.xyz / in.sun.w;
  float2 at = float2(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
  if (all(at > 0) && all(at < 1) && p.z < 1) {
    float open = 0;
    for (int y = -1; y <= 1; y++)
      for (int x = -1; x <= 1; x++)
        open += shade.sample_compare(s, at + float2(x, y) / 2048.0, p.z, level(0));
    lit *= open / 9;
  }
  float3 seen = mix(color * (0.35 + 0.75 * lit), color, max(in.glow, 0.0));
  float far = distance(in.world, light.eye.xyz) / light.eye.w;
  return float4(mix(light.sky.rgb, seen, exp(-far * far)), 1);
}
