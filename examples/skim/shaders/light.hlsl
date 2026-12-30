cbuffer Light : register(b0, space3) {
  float4 from;
  float4 sky;
  float4 eye;
};
Texture2D<float> shade : register(t0, space2);
SamplerComparisonState compare : register(s0, space2);

struct Mid {
  float3 world : TEXCOORD0;
  float3 normal : TEXCOORD1;
  float3 color : TEXCOORD2;
  float glow : TEXCOORD3;
  float4 sun : TEXCOORD4;
};

float4 fragment_main(Mid v) : SV_Target0 {
  float3 color = v.color;
  float2 g = v.world.xz / 8;
  float2 d = abs(frac(g - 0.5) - 0.5) / fwidth(g);
  if (v.glow < 0) color += float3(0.05, 0.35, 0.45) * (1 - min(min(d.x, d.y), 1.0));
  float lit = max(dot(normalize(v.normal), from.xyz), 0.0);
  float3 p = v.sun.xyz / v.sun.w;
  float2 at = float2(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
  if (all(at > 0) && all(at < 1) && p.z < 1) {
    float open = 0;
    for (int y = -1; y <= 1; y++)
      for (int x = -1; x <= 1; x++)
        open += shade.SampleCmpLevelZero(compare, at + float2(x, y) / 2048.0, p.z);
    lit *= open / 9;
  }
  float3 c = lerp(color * (0.35 + 0.75 * lit), color, max(v.glow, 0.0));
  float away = distance(v.world, eye.xyz) / eye.w;
  return float4(lerp(sky.rgb, c, exp(-away * away)), 1);
}
