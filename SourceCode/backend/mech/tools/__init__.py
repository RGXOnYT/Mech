"""Mech tools package. Importing it auto-loads the built-in tool modules.

To add a new tool: create a module here, decorate functions with
@register(...), and add the module to the import line below. The registry
advertises every registered tool to the model automatically — no other wiring.
"""
from . import registry  # noqa: F401
from . import file_tools, shell_tool, web_tool, util_tools, edit_tools  # noqa: F401
from . import power_tools  # noqa: F401  glob/list_dir/grep/multi_edit/run_python
from . import quiz_tool  # noqa: F401  multiple-choice quiz render/key/grade
