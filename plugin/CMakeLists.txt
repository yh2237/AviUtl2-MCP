cmake_minimum_required(VERSION 3.24)
project(aviutl2_mcp_bridge LANGUAGES CXX)

include(CTest)

set(AVIUTL2_SDK_DIR "" CACHE PATH "Directory containing plugin2.h and logger2.h")
if(NOT EXISTS "${AVIUTL2_SDK_DIR}/plugin2.h")
  message(FATAL_ERROR "Set AVIUTL2_SDK_DIR to the official AviUtl2 SDK header directory")
endif()

file(STRINGS "${AVIUTL2_SDK_DIR}/plugin2.h" sdk_workspace_api REGEX "create_project" LIMIT_COUNT 1)
if(NOT sdk_workspace_api)
  message(FATAL_ERROR "Use the official AviUtl2 SDK dated 2026-09-19 or newer (scene/project/output APIs are required)")
endif()

file(STRINGS "${AVIUTL2_SDK_DIR}/plugin2.h" sdk_layer_color_api REGEX "set_layer_color" LIMIT_COUNT 1)
if(NOT sdk_layer_color_api)
  message(FATAL_ERROR "Use the official AviUtl2 SDK dated 2026-10-10 or newer (layer color APIs are required)")
endif()

file(STRINGS "${AVIUTL2_SDK_DIR}/plugin2.h" sdk_figure_name_api REGEX "enum_figure_name" LIMIT_COUNT 1)
if(NOT sdk_figure_name_api)
  message(FATAL_ERROR "Use the official AviUtl2 SDK dated 2026-11-28 or newer (figure/transition name APIs are required)")
endif()

file(STRINGS "${AVIUTL2_SDK_DIR}/filter2.h" sdk_pixel_constructor REGEX "constexpr PIXEL_RGBA[(]" LIMIT_COUNT 1)
if(NOT sdk_pixel_constructor)
  message(FATAL_ERROR "Use the official AviUtl2 SDK dated 2026-12-12 or newer (get_layer_color changed its calling convention)")
endif()

include(FetchContent)
FetchContent_Declare(
  nlohmann_json
  GIT_REPOSITORY https://github.com/nlohmann/json.git
  GIT_TAG v3.12.0
  GIT_SHALLOW TRUE
)
FetchContent_MakeAvailable(nlohmann_json)

add_library(aviutl2_mcp_bridge SHARED src/bridge.cpp)
target_compile_features(aviutl2_mcp_bridge PRIVATE cxx_std_20)
target_include_directories(aviutl2_mcp_bridge SYSTEM PRIVATE "${AVIUTL2_SDK_DIR}")
target_link_libraries(aviutl2_mcp_bridge PRIVATE nlohmann_json::nlohmann_json ws2_32 user32)
target_compile_definitions(aviutl2_mcp_bridge PRIVATE WIN32_LEAN_AND_MEAN NOMINMAX)

if(MSVC)
  target_compile_options(aviutl2_mcp_bridge PRIVATE /W4 /EHsc /utf-8)
else()
  target_compile_options(aviutl2_mcp_bridge PRIVATE -Wall -Wextra -Wpedantic)
endif()

set_target_properties(aviutl2_mcp_bridge PROPERTIES
  PREFIX ""
  SUFFIX ".aux2"
  OUTPUT_NAME "aviutl2-mcp-bridge"
)

if(BUILD_TESTING)
  add_executable(aviutl2_mcp_bridge_test tests/bridge_test.cpp)
  target_compile_features(aviutl2_mcp_bridge_test PRIVATE cxx_std_20)
  target_include_directories(aviutl2_mcp_bridge_test SYSTEM PRIVATE "${AVIUTL2_SDK_DIR}")
  target_link_libraries(aviutl2_mcp_bridge_test PRIVATE nlohmann_json::nlohmann_json ws2_32 user32)
  if(MSVC)
    target_compile_options(aviutl2_mcp_bridge_test PRIVATE /W4 /EHsc /utf-8 /UNDEBUG)
  else()
    target_compile_options(aviutl2_mcp_bridge_test PRIVATE -UNDEBUG)
  endif()
  add_test(NAME bridge_dispatch COMMAND aviutl2_mcp_bridge_test)
endif()
