// What gpu.contract calls: a window and SDL3's GPU interface, which draws with
// Metal, Vulkan or Direct3D 12. SDL has rules that it tests in debug builds only,
// or never: what is bound when, how far a draw reads, that a device outlives
// what is made with it. They are kept or tested here.
#include <SDL3/SDL.h>

#include <algorithm>
#include <array>
#include <atomic>
#include <cerrno>
#include <cstdint>
#include <cstring>
#include <memory>
#include <string_view>
#ifdef _WIN32
#include <d3dcompiler.h>
#endif

namespace bz::gpu {

enum : int { failed = -1, hidden = -2, misuse = -3, range = -4, bad_shader = -5 };

template <class T>
T* none(int code) noexcept {
  errno = code;
  return nullptr;
}

struct Pointer {
  float x;
  float y;
  float dx;
  float dy;
  float wheel;
  bool left;
  bool right;
};

// Scratch is what a pass draws in before its samples become one, and how near
// that is.
struct Scratch {
  SDL_GPUTexture* many = nullptr;
  SDL_GPUTexture* depth = nullptr;
  Uint32 w = 0;
  Uint32 h = 0;
};

// Core is the device and its window. Each thing made with it holds it, so it
// ends with the last of them.
struct Core {
  std::atomic<int> refs = 1;
  SDL_GPUDevice* dev = nullptr;
  SDL_Window* win = nullptr;
  SDL_GPUTextureFormat color = SDL_GPU_TEXTUREFORMAT_R8G8B8A8_UNORM;
  SDL_GPUSampleCount samples = SDL_GPU_SAMPLECOUNT_1;
  SDL_GPUSampler* smooth = nullptr;
  SDL_GPUSampler* crisp = nullptr;
  SDL_GPUSampler* shade = nullptr;
  SDL_GPUTexture* shot = nullptr;  // without a window, what is drawn
  Uint32 w = 0;
  Uint32 h = 0;
  Scratch scratch;
  bool closed = false;
  std::array<bool, SDL_SCANCODE_COUNT> pressed{};
  Pointer pointer{};
  // Without a window: the last frames that were handed in, and whose turn it is.
  std::array<std::atomic<SDL_GPUFence*>, 2> busy{};
  std::atomic<unsigned> turn = 0;
};

inline constexpr SDL_GPUTextureFormat depth_format = SDL_GPU_TEXTUREFORMAT_D32_FLOAT;

inline Core* hold(Core* c) noexcept {
  c->refs.fetch_add(1, std::memory_order_relaxed);
  return c;
}

inline void let_go(Core* c) noexcept {
  if (c->refs.fetch_sub(1, std::memory_order_acq_rel) != 1) return;
  if (c->dev != nullptr) {
    SDL_WaitForGPUIdle(c->dev);
    for (auto& f : c->busy) {
      if (f != nullptr) SDL_ReleaseGPUFence(c->dev, f);
    }
    for (SDL_GPUSampler* s : {c->smooth, c->crisp, c->shade}) SDL_ReleaseGPUSampler(c->dev, s);
    for (SDL_GPUTexture* t : {c->shot, c->scratch.many, c->scratch.depth})
      SDL_ReleaseGPUTexture(c->dev, t);
    if (c->win != nullptr) SDL_ReleaseWindowFromGPUDevice(c->dev, c->win);
    SDL_DestroyGPUDevice(c->dev);
  }
  // Only the main thread may end a window; the system does it at the end otherwise.
  if (SDL_IsMainThread()) {
    // Without one SDL would say so, in place of what went wrong before.
    if (c->win != nullptr) SDL_DestroyWindow(c->win);
    SDL_QuitSubSystem(SDL_INIT_VIDEO);
  }
  delete c;
}

// Part is a thing made with a device.
template <class T, void (*Release)(SDL_GPUDevice*, T*)>
struct Part {
  Core* core;
  T* it = nullptr;

  explicit Part(Core* c) noexcept : core(hold(c)) {}
  Part(const Part&) = delete;
  Part& operator=(const Part&) = delete;
  Part(Part&&) = delete;
  Part& operator=(Part&&) = delete;
  ~Part() {
    if (it != nullptr) Release(core->dev, it);
    let_go(core);
  }
};

struct Buffer : Part<SDL_GPUBuffer, SDL_ReleaseGPUBuffer> {
  using Part::Part;
  Uint32 cap = 0;
  Uint32 used = 0;  // bytes that were written
  Uint32 top = 0;   // the highest index in it
  bool indices = false;
};

struct Texture : Part<SDL_GPUTexture, SDL_ReleaseGPUTexture> {
  using Part::Part;
  Uint32 w = 0;
  Uint32 h = 0;
  bool depth = false;
  bool target = false;
  bool ready = false;  // something is in it
  Scratch scratch;

  Texture(const Texture&) = delete;
  Texture& operator=(const Texture&) = delete;
  Texture(Texture&&) = delete;
  Texture& operator=(Texture&&) = delete;
  ~Texture() {
    SDL_ReleaseGPUTexture(core->dev, scratch.many);
    SDL_ReleaseGPUTexture(core->dev, scratch.depth);
  }
};

struct Uses {
  std::int32_t uniforms;
  std::int32_t textures;
};

struct Shader : Part<SDL_GPUShader, SDL_ReleaseGPUShader> {
  using Part::Part;
  Uses uses{};
  bool vertex = false;
};

// Reads is how a pipeline reads its buffers: the bytes for each vertex and each
// instance, 0 for no such buffer.
struct Reads {
  Uint32 vertex = 0;
  Uint32 instance = 0;
  Uses in_vertex{};
  Uses in_fragment{};
  bool depth_only = false;
};

struct Pipeline : Part<SDL_GPUGraphicsPipeline, SDL_ReleaseGPUGraphicsPipeline> {
  using Part::Part;
  Reads reads{};
};

struct Style {
  bool depth_only;
  bool any_side;
  bool see_through;
  bool ignore_depth;
  bool lines;
};

struct Frame {
  Core* core;
  SDL_GPUCommandBuffer* cmd = nullptr;
  SDL_GPUTexture* screen = nullptr;
  Uint32 w = 0;
  Uint32 h = 0;
  SDL_ThreadID thread = SDL_GetCurrentThreadID();
  SDL_GPURenderPass* pass = nullptr;
  SDL_GPUTexture* into = nullptr;
  bool depth_only = false;
  bool piped = false;
  Reads reads{};
  // How many the buffers that are bound have.
  Uint32 vertices = 0;
  Uint32 instances = 0;
  Uint32 indices = 0;
  Uint32 top = 0;
  Uint32 textures = 0;  // a bit for each that is bound
  Uint32 vertex_data = 0;
  Uint32 fragment_data = 0;
};

inline SDL_GPUSampler* sampler(Core* c, SDL_GPUFilter filter, SDL_GPUSamplerAddressMode edge,
                               bool compare) noexcept {
  SDL_GPUSamplerCreateInfo i{};
  i.min_filter = i.mag_filter = filter;
  i.mipmap_mode = filter == SDL_GPU_FILTER_LINEAR ? SDL_GPU_SAMPLERMIPMAPMODE_LINEAR
                                                  : SDL_GPU_SAMPLERMIPMAPMODE_NEAREST;
  i.address_mode_u = i.address_mode_v = i.address_mode_w = edge;
  i.max_lod = 32;
  i.enable_compare = compare;
  i.compare_op = SDL_GPU_COMPAREOP_LESS_OR_EQUAL;
  return SDL_CreateGPUSampler(c->dev, &i);
}

inline SDL_GPUTexture* make(Core* c, SDL_GPUTextureFormat format, SDL_GPUTextureUsageFlags usage,
                            Uint32 w, Uint32 h, SDL_GPUSampleCount samples,
                            Uint32 levels = 1) noexcept {
  SDL_GPUTextureCreateInfo i{};
  i.type = SDL_GPU_TEXTURETYPE_2D;
  i.format = format;
  i.usage = usage;
  i.width = w;
  i.height = h;
  i.layer_count_or_depth = 1;
  i.num_levels = levels;
  i.sample_count = samples;
  return SDL_CreateGPUTexture(c->dev, &i);
}

// open makes a device and, where there is a title, a window. Without one what is
// drawn is kept, for pixels.
inline Core* open(const char* title, int w, int h, bool sync) noexcept {
  if (!SDL_IsMainThread()) return none<Core>(misuse);
  const bool shown = title != nullptr;
#ifdef __linux__
  // Where there is no screen at all, too. Metal needs the system's own.
  if (!shown) SDL_SetHint(SDL_HINT_VIDEO_DRIVER, "offscreen");
#endif
  if (!SDL_InitSubSystem(SDL_INIT_VIDEO)) return none<Core>(failed);
  Core* c = new (std::nothrow) Core;
  if (c == nullptr) {
    SDL_QuitSubSystem(SDL_INIT_VIDEO);
    return none<Core>(failed);
  }
  const auto fail = [c] {
    let_go(c);
    return none<Core>(failed);
  };
  c->dev = SDL_CreateGPUDevice(
      SDL_GPU_SHADERFORMAT_MSL | SDL_GPU_SHADERFORMAT_SPIRV | SDL_GPU_SHADERFORMAT_DXBC, false,
      nullptr);
  if (c->dev == nullptr) return fail();
  c->w = static_cast<Uint32>(w);
  c->h = static_cast<Uint32>(h);
  if (shown) {
    c->win = SDL_CreateWindow(title, w, h, SDL_WINDOW_HIGH_PIXEL_DENSITY | SDL_WINDOW_RESIZABLE);
    if (c->win == nullptr) return fail();
    if (!SDL_ClaimWindowForGPUDevice(c->dev, c->win)) {
      // To give up what was not claimed would be the error that is told.
      SDL_DestroyWindow(c->win);
      c->win = nullptr;
      return fail();
    }
    if (!sync) {
      for (const SDL_GPUPresentMode m :
           {SDL_GPU_PRESENTMODE_MAILBOX, SDL_GPU_PRESENTMODE_IMMEDIATE}) {
        if (SDL_WindowSupportsGPUPresentMode(c->dev, c->win, m) &&
            SDL_SetGPUSwapchainParameters(c->dev, c->win, SDL_GPU_SWAPCHAINCOMPOSITION_SDR, m)) {
          break;
        }
      }
    }
    c->color = SDL_GetGPUSwapchainTextureFormat(c->dev, c->win);
  } else {
    c->shot =
        make(c, c->color, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, c->w, c->h, SDL_GPU_SAMPLECOUNT_1);
    if (c->shot == nullptr) return fail();
  }
  if (SDL_GPUTextureSupportsSampleCount(c->dev, c->color, SDL_GPU_SAMPLECOUNT_4) &&
      SDL_GPUTextureSupportsSampleCount(c->dev, depth_format, SDL_GPU_SAMPLECOUNT_4)) {
    c->samples = SDL_GPU_SAMPLECOUNT_4;
  }
  c->smooth = sampler(c, SDL_GPU_FILTER_LINEAR, SDL_GPU_SAMPLERADDRESSMODE_REPEAT, false);
  c->crisp = sampler(c, SDL_GPU_FILTER_NEAREST, SDL_GPU_SAMPLERADDRESSMODE_REPEAT, false);
  c->shade = sampler(c, SDL_GPU_FILTER_LINEAR, SDL_GPU_SAMPLERADDRESSMODE_CLAMP_TO_EDGE, true);
  if (c->smooth == nullptr || c->crisp == nullptr || c->shade == nullptr) return fail();
  return c;
}

// events takes in what the system has for the window; false once it was closed.
inline bool events(Core* c) noexcept {
  c->pressed.fill(false);
  c->pointer.dx = c->pointer.dy = c->pointer.wheel = 0;
  if (!SDL_IsMainThread()) return !c->closed;
  SDL_Event e;
  while (SDL_PollEvent(&e)) {
    switch (e.type) {
      case SDL_EVENT_QUIT:
      case SDL_EVENT_WINDOW_CLOSE_REQUESTED: c->closed = true; break;
      case SDL_EVENT_KEY_DOWN:
        if (!e.key.repeat && e.key.scancode < SDL_SCANCODE_COUNT)
          c->pressed.at(e.key.scancode) = true;
        break;
      case SDL_EVENT_MOUSE_MOTION:
        c->pointer.dx += e.motion.xrel;
        c->pointer.dy += e.motion.yrel;
        break;
      case SDL_EVENT_MOUSE_WHEEL: c->pointer.wheel += e.wheel.y; break;
      default: break;
    }
  }
  const SDL_MouseButtonFlags b = SDL_GetMouseState(&c->pointer.x, &c->pointer.y);
  c->pointer.left = (b & SDL_BUTTON_LMASK) != 0;
  c->pointer.right = (b & SDL_BUTTON_RMASK) != 0;
  return !c->closed;
}

inline bool down(int key) noexcept {
  int n = 0;
  const bool* keys = SDL_GetKeyboardState(&n);
  return keys != nullptr && key < n && keys[key];
}

inline std::size_t message(unsigned char* to, std::size_t cap) noexcept {
  const std::string_view m = SDL_GetError();
  const std::size_t n = std::min(cap, m.size());
  std::memcpy(to, m.data(), n);
  return n;
}

inline Buffer* buffer(Core* c, std::size_t bytes, bool indices) noexcept {
  std::unique_ptr<Buffer> b(new (std::nothrow) Buffer(c));
  if (b == nullptr) return none<Buffer>(failed);
  b->cap = static_cast<Uint32>(bytes);
  b->indices = indices;
  SDL_GPUBufferCreateInfo i{};
  i.usage = indices ? SDL_GPU_BUFFERUSAGE_INDEX : SDL_GPU_BUFFERUSAGE_VERTEX;
  i.size = b->cap;
  b->it = SDL_CreateGPUBuffer(c->dev, &i);
  return b->it != nullptr ? b.release() : none<Buffer>(failed);
}

// Upload is memory that both processors see, with a copy of `bytes` in it.
inline SDL_GPUTransferBuffer* upload(Core* c, const void* from, Uint32 bytes) noexcept {
  SDL_GPUTransferBufferCreateInfo i{};
  i.usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD;
  i.size = bytes;
  SDL_GPUTransferBuffer* t = SDL_CreateGPUTransferBuffer(c->dev, &i);
  if (t == nullptr) return nullptr;
  void* p = SDL_MapGPUTransferBuffer(c->dev, t, false);
  if (p == nullptr) {
    SDL_ReleaseGPUTransferBuffer(c->dev, t);
    return nullptr;
  }
  std::memcpy(p, from, bytes);
  SDL_UnmapGPUTransferBuffer(c->dev, t);
  return t;
}

// fill replaces all that is in a buffer. What was drawn with it before, and is not
// done yet, keeps the old.
inline int fill(Buffer* b, const void* from, std::size_t bytes, bool indices, Uint32 top) noexcept {
  if (b->indices != indices) return misuse;
  if (bytes > b->cap) return range;
  if (bytes == 0) {
    b->used = 0;
    return 0;
  }
  Core* c = b->core;
  SDL_GPUTransferBuffer* t = upload(c, from, static_cast<Uint32>(bytes));
  if (t == nullptr) return failed;
  SDL_GPUCommandBuffer* cmd = SDL_AcquireGPUCommandBuffer(c->dev);
  if (cmd == nullptr) {
    SDL_ReleaseGPUTransferBuffer(c->dev, t);
    return failed;
  }
  SDL_GPUCopyPass* copy = SDL_BeginGPUCopyPass(cmd);
  const SDL_GPUTransferBufferLocation at{t, 0};
  const SDL_GPUBufferRegion to{b->it, 0, static_cast<Uint32>(bytes)};
  SDL_UploadToGPUBuffer(copy, &at, &to, true);
  SDL_EndGPUCopyPass(copy);
  SDL_ReleaseGPUTransferBuffer(c->dev, t);
  if (!SDL_SubmitGPUCommandBuffer(cmd)) return failed;
  b->used = static_cast<Uint32>(bytes);
  b->top = top;
  return 0;
}

inline int fill_indices(Buffer* b, const std::uint32_t* xs, std::size_t n) noexcept {
  std::uint32_t top = 0;
  for (std::size_t i = 0; i < n; i++) top = std::max(top, xs[i]);
  return fill(b, xs, n * sizeof *xs, true, top);
}

inline Texture* texture(Core* c, int w, int h, bool depth) noexcept {
  std::unique_ptr<Texture> t(new (std::nothrow) Texture(c));
  if (t == nullptr) return none<Texture>(failed);
  t->w = static_cast<Uint32>(w);
  t->h = static_cast<Uint32>(h);
  t->depth = depth;
  t->target = true;
  t->it = make(c, depth ? depth_format : c->color,
               SDL_GPU_TEXTUREUSAGE_SAMPLER | (depth ? SDL_GPU_TEXTUREUSAGE_DEPTH_STENCIL_TARGET
                                                     : SDL_GPU_TEXTUREUSAGE_COLOR_TARGET),
               t->w, t->h, SDL_GPU_SAMPLECOUNT_1);
  return t->it != nullptr ? t.release() : none<Texture>(failed);
}

inline Texture* image(Core* c, int w, int h, const unsigned char* pixels, std::size_t n) noexcept {
  if (n != static_cast<std::size_t>(w) * static_cast<std::size_t>(h) * 4)
    return none<Texture>(range);
  std::unique_ptr<Texture> t(new (std::nothrow) Texture(c));
  if (t == nullptr) return none<Texture>(failed);
  t->w = static_cast<Uint32>(w);
  t->h = static_cast<Uint32>(h);
  Uint32 levels = 1;
  for (Uint32 m = std::max(t->w, t->h); m > 1; m /= 2) levels++;
  t->it = make(c, SDL_GPU_TEXTUREFORMAT_R8G8B8A8_UNORM,
               SDL_GPU_TEXTUREUSAGE_SAMPLER | SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, t->w, t->h,
               SDL_GPU_SAMPLECOUNT_1, levels);
  if (t->it == nullptr) return none<Texture>(failed);
  SDL_GPUTransferBuffer* up = upload(c, pixels, static_cast<Uint32>(n));
  if (up == nullptr) return none<Texture>(failed);
  SDL_GPUCommandBuffer* cmd = SDL_AcquireGPUCommandBuffer(c->dev);
  if (cmd == nullptr) {
    SDL_ReleaseGPUTransferBuffer(c->dev, up);
    return none<Texture>(failed);
  }
  SDL_GPUCopyPass* copy = SDL_BeginGPUCopyPass(cmd);
  SDL_GPUTextureTransferInfo from{};
  from.transfer_buffer = up;
  SDL_GPUTextureRegion to{};
  to.texture = t->it;
  to.w = t->w;
  to.h = t->h;
  to.d = 1;
  SDL_UploadToGPUTexture(copy, &from, &to, false);
  SDL_EndGPUCopyPass(copy);
  if (levels > 1) SDL_GenerateMipmapsForGPUTexture(cmd, t->it);
  SDL_ReleaseGPUTransferBuffer(c->dev, up);
  if (!SDL_SubmitGPUCommandBuffer(cmd)) return none<Texture>(failed);
  t->ready = true;
  return t.release();
}

struct Code {
  const unsigned char* at;
  std::size_t n;
};

// shader takes of three texts the one that the device reads. Metal's is compiled by
// the system when it runs, and so is Direct3D's.
inline Shader* shader(Core* c, Code msl, Code spirv, Code hlsl, const Uses* uses,
                      bool vertex) noexcept {
  std::unique_ptr<Shader> s(new (std::nothrow) Shader(c));
  if (s == nullptr) return none<Shader>(failed);
  s->uses = *uses;
  s->vertex = vertex;
  SDL_GPUShaderCreateInfo i{};
  i.stage = vertex ? SDL_GPU_SHADERSTAGE_VERTEX : SDL_GPU_SHADERSTAGE_FRAGMENT;
  i.num_samplers = static_cast<Uint32>(uses->textures);
  i.num_uniform_buffers = static_cast<Uint32>(uses->uniforms);
  i.entrypoint = vertex ? "vertex_main" : "fragment_main";
  const SDL_GPUShaderFormat formats = SDL_GetGPUShaderFormats(c->dev);
  if ((formats & SDL_GPU_SHADERFORMAT_MSL) != 0) {
    if (msl.n == 0) return none<Shader>(bad_shader);
    i.format = SDL_GPU_SHADERFORMAT_MSL;
    // SDL wants a zero after it.
    char* text = static_cast<char*>(SDL_malloc(msl.n + 1));
    if (text == nullptr) return none<Shader>(failed);
    std::memcpy(text, msl.at, msl.n);
    text[msl.n] = 0;
    i.code = reinterpret_cast<const Uint8*>(text);
    i.code_size = msl.n + 1;
    s->it = SDL_CreateGPUShader(c->dev, &i);
    SDL_free(text);
  } else if ((formats & SDL_GPU_SHADERFORMAT_SPIRV) != 0) {
    // Its words may lie anywhere in the program.
    if (spirv.n < 20 || spirv.n % 4 != 0) return none<Shader>(bad_shader);
    void* words = SDL_malloc(spirv.n);
    if (words == nullptr) return none<Shader>(failed);
    std::memcpy(words, spirv.at, spirv.n);
    i.format = SDL_GPU_SHADERFORMAT_SPIRV;
    i.entrypoint = "main";
    i.code = static_cast<const Uint8*>(words);
    i.code_size = spirv.n;
    s->it = SDL_CreateGPUShader(c->dev, &i);
    SDL_free(words);
  } else {
#ifdef _WIN32
    // It comes with Windows.
    SDL_SharedObject* dll = SDL_LoadObject("d3dcompiler_47.dll");
    if (dll == nullptr) return none<Shader>(failed);
    const auto compile =
        reinterpret_cast<decltype(&D3DCompile)>(SDL_LoadFunction(dll, "D3DCompile"));
    ID3DBlob* code = nullptr;
    ID3DBlob* why = nullptr;
    if (compile != nullptr && SUCCEEDED(compile(hlsl.at, hlsl.n, nullptr, nullptr, nullptr,
                                                i.entrypoint, vertex ? "vs_5_1" : "ps_5_1",
                                                D3DCOMPILE_OPTIMIZATION_LEVEL3, 0, &code, &why))) {
      i.format = SDL_GPU_SHADERFORMAT_DXBC;
      i.code = static_cast<const Uint8*>(code->GetBufferPointer());
      i.code_size = code->GetBufferSize();
      s->it = SDL_CreateGPUShader(c->dev, &i);
    } else if (why != nullptr) {
      SDL_SetError("%.*s", static_cast<int>(why->GetBufferSize()),
                   static_cast<const char*>(why->GetBufferPointer()));
    }
    if (code != nullptr) code->Release();
    if (why != nullptr) why->Release();
    SDL_UnloadObject(dll);
#else
    (void)hlsl;
#endif
  }
  return s->it != nullptr ? s.release() : none<Shader>(bad_shader);
}

struct Layout {
  std::array<SDL_GPUVertexAttribute, 16> attributes{};
  std::array<SDL_GPUVertexBufferDescription, 2> buffers{};
  Uint32 count = 0;
  Uint32 slots = 0;
  Reads reads{};
};

// read_layout reads "3 3 | 4 4": the floats of each value of a vertex and, after
// the bar, of an instance.
inline bool read_layout(std::string_view text, Layout* to) noexcept {
  constexpr std::array<SDL_GPUVertexElementFormat, 4> floats = {
      SDL_GPU_VERTEXELEMENTFORMAT_FLOAT, SDL_GPU_VERTEXELEMENTFORMAT_FLOAT2,
      SDL_GPU_VERTEXELEMENTFORMAT_FLOAT3, SDL_GPU_VERTEXELEMENTFORMAT_FLOAT4};
  bool instance = false;
  Uint32 pitch = 0;
  const auto end_group = [&] {
    if (pitch == 0) return;
    to->buffers.at(to->slots) = {
        to->slots, pitch,
        instance ? SDL_GPU_VERTEXINPUTRATE_INSTANCE : SDL_GPU_VERTEXINPUTRATE_VERTEX, 0};
    to->slots++;
    (instance ? to->reads.instance : to->reads.vertex) = pitch;
    pitch = 0;
  };
  for (const char x : text) {
    if (x == ' ') continue;
    if (x == '|' && !instance) {
      end_group();
      instance = true;
    } else if (x >= '1' && x <= '4' && to->count < to->attributes.size()) {
      const auto n = static_cast<Uint32>(x - '0');
      to->attributes.at(to->count) = {to->count, to->slots, floats.at(n - 1), pitch};
      to->count++;
      pitch += n * 4;
    } else {
      return false;
    }
  }
  end_group();
  return true;
}

inline Pipeline* pipeline(Core* c, const Shader* vertex, const Shader* fragment,
                          std::string_view layout, const Style* style) noexcept {
  if (!vertex->vertex || fragment->vertex || vertex->core != c || fragment->core != c) {
    return none<Pipeline>(misuse);
  }
  Layout wanted;
  if (!read_layout(layout, &wanted)) return none<Pipeline>(range);
  std::unique_ptr<Pipeline> p(new (std::nothrow) Pipeline(c));
  if (p == nullptr) return none<Pipeline>(failed);
  p->reads = wanted.reads;
  p->reads.in_vertex = vertex->uses;
  p->reads.in_fragment = fragment->uses;
  p->reads.depth_only = style->depth_only;
  SDL_GPUColorTargetDescription color{};
  color.format = c->color;
  if (style->see_through) {
    color.blend_state.enable_blend = true;
    color.blend_state.src_color_blendfactor = SDL_GPU_BLENDFACTOR_SRC_ALPHA;
    color.blend_state.dst_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA;
    color.blend_state.color_blend_op = SDL_GPU_BLENDOP_ADD;
    color.blend_state.src_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE;
    color.blend_state.dst_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA;
    color.blend_state.alpha_blend_op = SDL_GPU_BLENDOP_ADD;
  }
  SDL_GPUGraphicsPipelineCreateInfo i{};
  i.vertex_shader = vertex->it;
  i.fragment_shader = fragment->it;
  i.vertex_input_state = {wanted.buffers.data(), wanted.slots, wanted.attributes.data(),
                          wanted.count};
  i.primitive_type =
      style->lines ? SDL_GPU_PRIMITIVETYPE_LINELIST : SDL_GPU_PRIMITIVETYPE_TRIANGLELIST;
  i.rasterizer_state.cull_mode = style->any_side ? SDL_GPU_CULLMODE_NONE : SDL_GPU_CULLMODE_BACK;
  i.rasterizer_state.front_face = SDL_GPU_FRONTFACE_COUNTER_CLOCKWISE;
  i.rasterizer_state.enable_depth_clip = true;
  if (style->depth_only) {
    // Or what is lit has stripes of its own shadow.
    i.rasterizer_state.enable_depth_bias = true;
    i.rasterizer_state.depth_bias_constant_factor = 2;
    i.rasterizer_state.depth_bias_slope_factor = 3;
  }
  i.multisample_state.sample_count = style->depth_only ? SDL_GPU_SAMPLECOUNT_1 : c->samples;
  i.depth_stencil_state.compare_op = SDL_GPU_COMPAREOP_LESS;
  i.depth_stencil_state.enable_depth_test = !style->ignore_depth;
  i.depth_stencil_state.enable_depth_write = !style->ignore_depth && !style->see_through;
  i.target_info = {style->depth_only ? nullptr : &color,
                   style->depth_only ? 0U : 1U,
                   depth_format,
                   true,
                   0,
                   0,
                   0};
  p->it = SDL_CreateGPUGraphicsPipeline(c->dev, &i);
  return p->it != nullptr ? p.release() : none<Pipeline>(bad_shader);
}

// begin waits until the screen takes another picture. Hidden: it takes none now, as
// the window is minimized.
inline Frame* begin(Core* c) noexcept {
  std::unique_ptr<Frame> f(new (std::nothrow) Frame{c});
  if (f == nullptr) return none<Frame>(failed);
  f->cmd = SDL_AcquireGPUCommandBuffer(c->dev);
  if (f->cmd == nullptr) return none<Frame>(failed);
  if (c->win == nullptr) {
    f->screen = c->shot;
    f->w = c->w;
    f->h = c->h;
  } else if (!SDL_IsMainThread() ||
             !SDL_WaitAndAcquireGPUSwapchainTexture(f->cmd, c->win, &f->screen, &f->w, &f->h)) {
    SDL_CancelGPUCommandBuffer(f->cmd);
    return none<Frame>(failed);
  }
  if (f->screen == nullptr) {
    SDL_SubmitGPUCommandBuffer(f->cmd);
    return none<Frame>(hidden);
  }
  hold(c);
  return f.release();
}

inline void end_pass(Frame* f) noexcept {
  if (f->pass != nullptr) SDL_EndGPURenderPass(f->pass);
  f->pass = nullptr;
  f->into = nullptr;
  f->piped = false;
}

inline bool here(const Frame* f) noexcept { return f->thread == SDL_GetCurrentThreadID(); }

// hand_in submits a frame that no window waits for, once the one before the last is
// drawn. Each takes some 50 MB until then, and a program makes them faster than a
// slow device draws them: 240 took all memory, and SDL does not look whether it got
// what it asked for.
inline bool hand_in(Core* c, SDL_GPUCommandBuffer* cmd) noexcept {
  SDL_GPUFence* mine = SDL_SubmitGPUCommandBufferAndAcquireFence(cmd);
  if (mine == nullptr) return false;
  SDL_GPUFence* before = c->busy[c->turn.fetch_add(1) % c->busy.size()].exchange(mine);
  if (before == nullptr) return true;
  const bool ok = SDL_WaitForGPUFences(c->dev, true, &before, 1);
  SDL_ReleaseGPUFence(c->dev, before);
  return ok;
}

inline int submit(Frame* f) noexcept {
  end_pass(f);
  const bool ok = here(f) && (f->core->win == nullptr ? hand_in(f->core, f->cmd)
                                                      : SDL_SubmitGPUCommandBuffer(f->cmd));
  let_go(f->core);
  delete f;
  return ok ? 0 : failed;
}

inline void drop(Frame* f) noexcept { submit(f); }

// fit makes the textures of a size, where the last were of another.
inline bool fit(Core* c, Scratch* s, Uint32 w, Uint32 h) noexcept {
  if (s->depth != nullptr && s->w == w && s->h == h) return true;
  SDL_ReleaseGPUTexture(c->dev, s->many);
  SDL_ReleaseGPUTexture(c->dev, s->depth);
  *s = {nullptr, nullptr, w, h};
  if (c->samples != SDL_GPU_SAMPLECOUNT_1) {
    s->many = make(c, c->color, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, w, h, c->samples);
    if (s->many == nullptr) return false;
  }
  s->depth = make(c, depth_format, SDL_GPU_TEXTUREUSAGE_DEPTH_STENCIL_TARGET, w, h, c->samples);
  return s->depth != nullptr;
}

inline int start(Frame* f, SDL_GPUTexture* to, Scratch* own, Uint32 w, Uint32 h,
                 SDL_FColor clear) noexcept {
  if (!here(f)) return misuse;
  end_pass(f);
  Core* c = f->core;
  if (!fit(c, own, w, h)) return failed;
  SDL_GPUColorTargetInfo color{};
  color.clear_color = clear;
  color.load_op = SDL_GPU_LOADOP_CLEAR;
  color.texture = to;
  color.store_op = SDL_GPU_STOREOP_STORE;
  if (own->many != nullptr) {
    color.texture = own->many;
    color.resolve_texture = to;
    color.store_op = SDL_GPU_STOREOP_RESOLVE;
    color.cycle = true;
  }
  SDL_GPUDepthStencilTargetInfo depth{};
  depth.texture = own->depth;
  depth.clear_depth = 1;
  depth.load_op = SDL_GPU_LOADOP_CLEAR;
  depth.store_op = SDL_GPU_STOREOP_DONT_CARE;
  depth.cycle = true;
  f->pass = SDL_BeginGPURenderPass(f->cmd, &color, 1, &depth);
  if (f->pass == nullptr) return failed;
  f->into = to;
  f->depth_only = false;
  return 0;
}

inline int pass(Frame* f, float r, float g, float b) noexcept {
  return start(f, f->screen, &f->core->scratch, f->w, f->h, {r, g, b, 1});
}

inline int pass_into(Frame* f, Texture* t, float r, float g, float b) noexcept {
  if (t->core != f->core || !t->target) return misuse;
  if (!t->depth) {
    const int code = start(f, t->it, &t->scratch, t->w, t->h, {r, g, b, 1});
    if (code == 0) t->ready = true;
    return code;
  }
  if (!here(f)) return misuse;
  end_pass(f);
  SDL_GPUDepthStencilTargetInfo depth{};
  depth.texture = t->it;
  depth.clear_depth = 1;
  depth.load_op = SDL_GPU_LOADOP_CLEAR;
  depth.store_op = SDL_GPU_STOREOP_STORE;
  depth.cycle = true;
  f->pass = SDL_BeginGPURenderPass(f->cmd, nullptr, 0, &depth);
  if (f->pass == nullptr) return failed;
  f->into = t->it;
  f->depth_only = true;
  t->ready = true;
  return 0;
}

inline int use(Frame* f, const Pipeline* p) noexcept {
  if (f->pass == nullptr || !here(f) || p->core != f->core ||
      p->reads.depth_only != f->depth_only) {
    return misuse;
  }
  SDL_BindGPUGraphicsPipeline(f->pass, p->it);
  f->reads = p->reads;
  f->piped = true;
  f->vertices = f->instances = f->indices = f->top = f->textures = 0;
  return 0;
}

inline int bind(Frame* f, const Buffer* b, bool instances) noexcept {
  const Uint32 pitch = instances ? f->reads.instance : f->reads.vertex;
  if (!f->piped || !here(f) || b->core != f->core || b->indices || pitch == 0) return misuse;
  const SDL_GPUBufferBinding at{b->it, 0};
  SDL_BindGPUVertexBuffers(f->pass, instances && f->reads.vertex != 0 ? 1 : 0, &at, 1);
  (instances ? f->instances : f->vertices) = b->used / pitch;
  return 0;
}

inline int bind_indices(Frame* f, const Buffer* b) noexcept {
  if (!f->piped || !here(f) || b->core != f->core || !b->indices) return misuse;
  const SDL_GPUBufferBinding at{b->it, 0};
  SDL_BindGPUIndexBuffer(f->pass, &at, SDL_GPU_INDEXELEMENTSIZE_32BIT);
  f->indices = b->used / 4;
  f->top = b->top;
  return 0;
}

inline int bind_texture(Frame* f, int slot, const Texture* t, bool crisp) noexcept {
  if (!f->piped || !here(f) || t->core != f->core || !t->ready || t->it == f->into) return misuse;
  if (slot >= f->reads.in_fragment.textures) return range;
  const Core* c = f->core;
  const SDL_GPUTextureSamplerBinding at{t->it, t->depth ? c->shade : crisp ? c->crisp : c->smooth};
  SDL_BindGPUFragmentSamplers(f->pass, static_cast<Uint32>(slot), &at, 1);
  f->textures |= 1U << static_cast<unsigned>(slot);
  return 0;
}

// uniforms gives a shader values that are the same for all it does. They stay for
// the frame.
inline int uniforms(Frame* f, int slot, const float* xs, std::size_t n, bool vertex) noexcept {
  if (!here(f)) return misuse;
  const auto bytes = static_cast<Uint32>(n * sizeof *xs);
  (vertex ? SDL_PushGPUVertexUniformData : SDL_PushGPUFragmentUniformData)(
      f->cmd, static_cast<Uint32>(slot), xs, bytes);
  (vertex ? f->vertex_data : f->fragment_data) |= 1U << static_cast<unsigned>(slot);
  return 0;
}

// lacks says whether a shader wants something that it was not given.
inline bool lacks(const Frame* f) noexcept {
  const auto all = [](std::int32_t n) { return (1U << static_cast<unsigned>(n)) - 1; };
  const Reads& r = f->reads;
  return (all(r.in_vertex.uniforms) & ~f->vertex_data) != 0 ||
         (all(r.in_fragment.uniforms) & ~f->fragment_data) != 0 ||
         (all(r.in_fragment.textures) & ~f->textures) != 0;
}

inline int draw(Frame* f, std::uint32_t n, std::uint32_t instances, bool indexed) noexcept {
  if (!f->piped || !here(f) || lacks(f)) return misuse;
  if (n == 0 || instances == 0) return 0;
  if (f->reads.instance != 0 && instances > f->instances) return range;
  if (indexed) {
    if (n > f->indices || (f->reads.vertex != 0 && f->top >= f->vertices)) return range;
    SDL_DrawGPUIndexedPrimitives(f->pass, n, instances, 0, 0, 0);
    return 0;
  }
  if (f->reads.vertex != 0 && n > f->vertices) return range;
  SDL_DrawGPUPrimitives(f->pass, n, instances, 0, 0);
  return 0;
}

inline int draw_all(Frame* f) noexcept {
  const bool indexed = f->indices != 0;
  return draw(f, indexed ? f->indices : f->vertices, f->reads.instance != 0 ? f->instances : 1,
              indexed);
}

// pixels copies what was drawn last without a window.
inline int pixels(Core* c, unsigned char* to, std::size_t n) noexcept {
  if (c->shot == nullptr) return misuse;
  if (n != static_cast<std::size_t>(c->w) * c->h * 4) return range;
  SDL_GPUTransferBufferCreateInfo i{};
  i.usage = SDL_GPU_TRANSFERBUFFERUSAGE_DOWNLOAD;
  i.size = static_cast<Uint32>(n);
  SDL_GPUTransferBuffer* t = SDL_CreateGPUTransferBuffer(c->dev, &i);
  if (t == nullptr) return failed;
  bool ok = false;
  if (SDL_GPUCommandBuffer* cmd = SDL_AcquireGPUCommandBuffer(c->dev); cmd != nullptr) {
    SDL_GPUCopyPass* copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureRegion from{};
    from.texture = c->shot;
    from.w = c->w;
    from.h = c->h;
    from.d = 1;
    SDL_GPUTextureTransferInfo at{};
    at.transfer_buffer = t;
    SDL_DownloadFromGPUTexture(copy, &from, &at);
    SDL_EndGPUCopyPass(copy);
    SDL_GPUFence* done = SDL_SubmitGPUCommandBufferAndAcquireFence(cmd);
    if (done != nullptr) {
      ok = SDL_WaitForGPUFences(c->dev, true, &done, 1);
      SDL_ReleaseGPUFence(c->dev, done);
    }
  }
  if (ok) {
    const void* p = SDL_MapGPUTransferBuffer(c->dev, t, false);
    ok = p != nullptr;
    if (ok) {
      std::memcpy(to, p, n);
      SDL_UnmapGPUTransferBuffer(c->dev, t);
    }
  }
  SDL_ReleaseGPUTransferBuffer(c->dev, t);
  return ok ? 0 : failed;
}

template <class T>
void drop(T* x) noexcept {
  delete x;
}

}  // namespace bz::gpu
