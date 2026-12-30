cbuffer Size : register(b0, space1) { float4 size; };
Texture2D<float4> t : register(t0, space2);
SamplerState s : register(s0, space2);

struct In { float2 at : TEXCOORD0; float4 color : TEXCOORD1; float2 place : TEXCOORD2; };
struct Mid { float4 at : SV_Position; float4 color : TEXCOORD0; float2 uv : TEXCOORD1; };

Mid vertex_main(In v) {
  Mid m;
  m.at = float4(v.at * size.xy + v.place, 0.5, 1);
  m.color = v.color;
  m.uv = v.at;
  return m;
}

float4 fragment_main(Mid m) : SV_Target0 {
  return m.color * t.Sample(s, m.uv);
}
