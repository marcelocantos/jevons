// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

#include "scan.h"

#include "Luau/Ast.h"
#include "Luau/Lexer.h"
#include "Luau/Parser.h"

#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <map>
#include <set>
#include <string>
#include <vector>

using namespace Luau;

namespace
{

struct Output
{
    std::string bytes;

    void add(char tag, unsigned line, const char* text, size_t length, unsigned column = 0)
    {
        uint32_t header[] = {line + 1, column, uint32_t(length)};
        bytes += tag;
        bytes.append(reinterpret_cast<const char*>(header), sizeof header);
        bytes.append(text, length);
    }

    void add(char tag, unsigned line, const std::string& text)
    {
        add(tag, line, text.data(), text.size());
    }
};

// Which local names a function, so a call to it can be followed.
struct Functions : AstVisitor
{
    std::map<AstLocal*, AstExprFunction*> known;

    bool visit(AstStatLocalFunction* node) override
    {
        known[node->name] = node->func;
        return true;
    }

    bool visit(AstStatLocal* node) override
    {
        for (size_t i = 0; i < node->vars.size && i < node->values.size; i++)
            if (auto function = node->values.data[i]->as<AstExprFunction>())
                known[node->vars.data[i]] = function;
        return true;
    }
};

struct Returns : AstVisitor
{
    std::vector<AstStatReturn*> found;

    bool visit(AstExprFunction*) override
    {
        return false;
    }

    bool visit(AstStatReturn* node) override
    {
        found.push_back(node);
        return true;
    }
};

struct State : AstVisitor
{
    Output& out;
    std::map<AstLocal*, AstExprFunction*>& functions;
    std::set<AstExprFunction*> following;
    std::set<AstLocal*> locals;
    std::set<std::string> globals;

    State(Output& out, std::map<AstLocal*, AstExprFunction*>& functions)
        : out(out)
        , functions(functions)
    {
    }

    // Does the function hand back a table it makes?
    bool returnsTable(AstExprFunction* function, size_t result)
    {
        if (!following.insert(function).second)
            return false;
        Returns returns;
        function->body->visit(&returns);
        bool table = false;
        for (auto node : returns.found)
            table = table || valueIsTable(node->list, result);
        following.erase(function);
        return table;
    }

    // The value a list gives its nth target. A call at the end can give several.
    bool valueIsTable(const AstArray<AstExpr*>& values, size_t n)
    {
        if (n < values.size)
            return isTable(values.data[n], 0);
        if (values.size == 0)
            return false;
        return values.data[values.size - 1]->is<AstExprCall>() && isTable(values.data[values.size - 1], n + 1 - values.size);
    }

    bool isTable(AstExpr* expr, size_t result)
    {
        if (expr->is<AstExprTable>())
            return true;
        if (auto group = expr->as<AstExprGroup>())
            return isTable(group->expr, 0);
        if (auto cast = expr->as<AstExprTypeAssertion>())
            return isTable(cast->expr, 0);
        if (auto choice = expr->as<AstExprIfElse>())
            return isTable(choice->trueExpr, 0) || isTable(choice->falseExpr, 0);
        if (auto binary = expr->as<AstExprBinary>())
            return binary->op == AstExprBinary::And && isTable(binary->right, 0) ||
                   binary->op == AstExprBinary::Or && (isTable(binary->left, 0) || isTable(binary->right, 0));
        auto call = expr->as<AstExprCall>();
        if (!call)
            return false;
        AstExpr* callee = call->func;
        if (auto instantiate = callee->as<AstExprInstantiate>())
            callee = instantiate->expr;
        while (auto group = callee->as<AstExprGroup>())
            callee = group->expr;
        if (auto function = callee->as<AstExprFunction>())
            return returnsTable(function, result);
        if (auto local = callee->as<AstExprLocal>())
        {
            auto known = functions.find(local->local);
            return known != functions.end() && returnsTable(known->second, result);
        }
        if (auto global = callee->as<AstExprGlobal>())
            return !strcmp(global->name.value, "setmetatable");
        if (auto index = callee->as<AstExprIndexName>())
            if (auto library = index->expr->as<AstExprGlobal>())
            {
                std::string name = std::string(library->name.value) + "." + index->index.value;
                return name == "table.create" || name == "table.clone" || name == "table.pack" || name == "table.freeze" ||
                       name == "string.split" || name == "buffer.create" || name == "buffer.fromstring";
            }
        return false;
    }

    // The path from a module-level name to a field, or "" when the target
    // belongs to a call or its key is computed.
    std::string path(AstExpr* expr)
    {
        if (auto local = expr->as<AstExprLocal>())
            return local->local->functionDepth == 0 ? local->local->name.value : "";
        if (auto global = expr->as<AstExprGlobal>())
            return global->name.value;
        if (auto group = expr->as<AstExprGroup>())
            return path(group->expr);
        if (auto cast = expr->as<AstExprTypeAssertion>())
            return path(cast->expr);
        AstExpr* object = nullptr;
        std::string field;
        if (auto name = expr->as<AstExprIndexName>())
        {
            object = name->expr;
            field = name->index.value;
        }
        else if (auto index = expr->as<AstExprIndexExpr>())
        {
            if (auto key = index->index->as<AstExprConstantString>())
            {
                object = index->expr;
                field.assign(key->value.data, key->value.size);
            }
        }
        std::string base = object ? path(object) : "";
        return base.empty() ? "" : base + " . " + field;
    }

    void hold(AstLocal* local)
    {
        if (local->functionDepth == 0 && locals.insert(local).second)
            out.add('m', local->location.begin.line, std::string("local ") + local->name.value);
    }

    bool visit(AstStatLocal* node) override
    {
        for (size_t i = 0; i < node->vars.size; i++)
        {
            AstLocal* local = node->vars.data[i];
            if (valueIsTable(node->values, i))
                hold(local);
            if (local->functionDepth == 0 && i < node->values.size)
                if (auto constant = node->values.data[i]->as<AstExprConstantString>())
                    out.add('n', local->location.begin.line,
                        std::string(local->name.value) + '\0' + std::string(constant->value.data, constant->value.size));
        }
        return true;
    }

    bool visit(AstStatAssign* node) override
    {
        for (size_t i = 0; i < node->vars.size; i++)
        {
            if (!valueIsTable(node->values, i))
                continue;
            AstExpr* target = node->vars.data[i];
            unsigned line = target->location.begin.line;
            if (auto local = target->as<AstExprLocal>())
                hold(local->local);
            else if (auto global = target->as<AstExprGlobal>())
            {
                if (globals.insert(global->name.value).second)
                    out.add('m', line, std::string("global ") + global->name.value);
            }
            else if (std::string name = path(target); !name.empty())
                out.add('m', line, name);
        }
        return true;
    }

    // rawset(M, "cache", {}) is M.cache = {} in other words.
    bool visit(AstExprCall* node) override
    {
        auto callee = node->func->as<AstExprGlobal>();
        if (callee && !strcmp(callee->name.value, "rawset") && node->args.size == 3 && isTable(node->args.data[2], 0))
            if (auto key = node->args.data[1]->as<AstExprConstantString>())
                if (std::string base = path(node->args.data[0]); !base.empty())
                    out.add('m', node->location.begin.line, base + " . " + std::string(key->value.data, key->value.size));
        return true;
    }
};

AstExpr* unwrap(AstExpr* value)
{
    for (;;)
        if (auto group = value->as<AstExprGroup>())
            value = group->expr;
        else if (auto cast = value->as<AstExprTypeAssertion>())
            value = cast->expr;
        else
            return value;
}

// A literal table made here cannot be an imported receiver. A later write
// makes that conclusion unsafe, even when the write is in another function.
struct LiteralLocals : AstVisitor
{
    std::set<AstLocal*> tables;
    std::set<AstLocal*> written;

    bool visit(AstStatLocal* node) override
    {
        for (size_t i = 0; i < node->vars.size && i < node->values.size; i++)
        {
            AstExpr* value = unwrap(node->values.data[i]);
            if (value->is<AstExprTable>())
                tables.insert(node->vars.data[i]);
        }
        return true;
    }

    void write(AstExpr* target)
    {
        if (auto local = target->as<AstExprLocal>())
            written.insert(local->local);
    }

    bool visit(AstStatAssign* node) override
    {
        for (auto target : node->vars)
            write(target);
        return true;
    }

    bool visit(AstStatCompoundAssign* node) override
    {
        write(node->var);
        return true;
    }

    bool visit(AstStatFunction* node) override
    {
        write(node->name);
        return true;
    }
};

// Track the actual bindings. Count a use of a receiver name whenever there
// is no proof it refers to a literal table.
struct Receivers : AstVisitor
{
    Output& out;
    const LiteralLocals& literals;
    std::map<AstLocal*, char> aliases;
    struct Member
    {
        char module;
        AstName name;
    };
    std::map<AstLocal*, Member> members;
    std::set<AstExpr*> initializers;
    std::string scope;

    Receivers(Output& out, const LiteralLocals& literals) : out(out), literals(literals) {}

    static char module(const std::string& name)
    {
        if (name == "host")
            return 'h';
        if (name == "facts")
            return 'f';
        if (name == "exchange")
            return 'q';
        return 0;
    }

    char receiver(AstExpr* value)
    {
        if (auto global = value->as<AstExprGlobal>())
            return module(global->name.value);
        if (auto local = value->as<AstExprLocal>())
        {
            auto alias = aliases.find(local->local);
            if (alias != aliases.end())
                return alias->second;
            if (!isLiteral(local->local))
                return module(local->local->name.value);
        }
        return 0;
    }

    static bool globalNamed(AstExpr* expr, const char* name)
    {
        auto global = expr->as<AstExprGlobal>();
        return global && !strcmp(global->name.value, name);
    }

    // require returns the module first. pcall returns a success flag first.
    static char imported(AstExprCall* call, size_t& result)
    {
        if (globalNamed(call->func, "require") && call->args.size == 1)
            result = 0;
        else if (globalNamed(call->func, "pcall") && call->args.size == 2 && globalNamed(call->args.data[0], "require"))
            result = 1;
        else
            return 0;
        auto name = call->args.data[result]->as<AstExprConstantString>();
        if (!name)
            return 0;
        std::string path(name->value.data, name->value.size);
        return module(path.substr(path.find_last_of('/') + 1));
    }

    bool isLiteral(AstLocal* local)
    {
        return literals.tables.count(local) && !literals.written.count(local);
    }

    bool visit(AstStatLocal* node) override
    {
        for (auto local : node->vars)
            mark(local->location.begin, 'x');
        for (size_t i = 0; i < node->vars.size && i < node->values.size; i++)
        {
            AstExpr* original = node->values.data[i];
            AstExpr* value = unwrap(original);
            if (char tag = receiver(value))
            {
                aliases[node->vars.data[i]] = tag;
                initializers.insert(value);
            }
            else if (auto call = value->as<AstExprCall>())
            {
                size_t result;
                char tag = imported(call, result);
                if (tag && (result == 0 || (original == value && i + 1 == node->values.size)) && i + result < node->vars.size)
                {
                    aliases[node->vars.data[i + result]] = tag;
                    initializers.insert(value);
                }
            }
            else if (auto index = value->as<AstExprIndexName>())
            {
                AstExpr* base = unwrap(index->expr);
                char tag = receiver(base);
                if (auto call = base->as<AstExprCall>())
                {
                    size_t result;
                    if (char importedTag = imported(call, result); importedTag && result == 0)
                        tag = importedTag;
                }
                if (tag)
                    members[node->vars.data[i]] = Member{tag, index->index};
            }
        }
        return true;
    }

    void mark(Position pos, char tag, const std::string& detail = "")
    {
        out.add(tag, pos.line, detail.data(), detail.size(), pos.column);
    }

    bool visit(AstExprFunction* node) override
    {
        for (auto arg : node->args)
        {
            mark(arg->location.begin, 'x');
            if (arg->annotation)
                arg->annotation->visit(this);
        }
        if (node->varargAnnotation)
            node->varargAnnotation->visit(this);
        if (node->returnAnnotation)
            node->returnAnnotation->visit(this);
        if (node->self)
            mark(node->self->location.begin, 'x');
        size_t before = scope.size();
        if (!scope.empty())
            scope += ".";
        scope += node->debugname.value ? node->debugname.value : "<anonymous>";
        node->body->visit(this);
        scope.resize(before);
        return false;
    }

    bool visit(AstExprIndexName* node) override
    {
        if (receiver(node->expr) == 'h' && (!strcmp(node->index.value, "after") || !strcmp(node->index.value, "cancel")))
            mark(node->expr->location.begin, 'c', scope.empty() ? "<module>" : scope);
        return true;
    }

    bool visit(AstExprCall* node) override
    {
        size_t result;
        if (!initializers.count(node))
            if (char tag = imported(node, result))
                mark(node->location.begin, 'r', std::string(1, tag));

        AstExpr* callable = unwrap(node->func);
        size_t firstArg = 0;
        if (globalNamed(callable, "pcall") && node->args.size > 0)
        {
            callable = unwrap(node->args.data[0]);
            firstArg = 1;
        }
        if (auto local = callable->as<AstExprLocal>())
        {
            auto member = members.find(local->local);
            if (member != members.end())
            {
                std::string detail = std::string(1, member->second.module) + " " + member->second.name.value;
                if (firstArg < node->args.size)
                {
                    const Location& arg = node->args.data[firstArg]->location;
                    detail += " " + std::to_string(arg.begin.line + 1) + " " + std::to_string(arg.begin.column) +
                              " " + std::to_string(arg.end.line + 1) + " " + std::to_string(arg.end.column);
                }
                mark(node->location.begin, 'a', detail);
            }
        }
        return true;
    }

    bool visit(AstExprGlobal* node) override
    {
        if (initializers.count(node))
            mark(node->location.begin, 'x');
        return true;
    }

    bool visit(AstExprLocal* node) override
    {
        if (initializers.count(node) || members.count(node->local) || (isLiteral(node->local) && !aliases.count(node->local)))
            mark(node->location.begin, 'x');
        else if (char tag = receiver(node))
            mark(node->location.begin, tag);
        return true;
    }
};

void tokens(Output& out, const char* text, size_t length, AstNameTable& names)
{
    std::vector<size_t> lines{0};
    for (size_t i = 0; i < length; i++)
        if (text[i] == '\n')
            lines.push_back(i + 1);
    auto offset = [&](Position at) { return lines[at.line] + at.column; };

    Lexer lexer(text, length, names);
    for (lexer.next(); lexer.current().type != Lexeme::Eof; lexer.next())
    {
        const Lexeme& item = lexer.current();
        bool opaque = false;
        switch (item.type)
        {
        case Lexeme::Comment:
        case Lexeme::BlockComment:
            continue;
        case Lexeme::RawString:
        case Lexeme::QuotedString:
        case Lexeme::InterpStringBegin:
        case Lexeme::InterpStringMid:
        case Lexeme::InterpStringEnd:
        case Lexeme::InterpStringSimple:
            opaque = true;
        default:
            break;
        }
        size_t begin = offset(item.location.begin);
        out.add(opaque ? 's' : 't', item.location.begin.line, text + begin, offset(item.location.end) - begin, item.location.begin.column);
    }
}

} // namespace

char* sqlpipecheck_scan(const char* text, size_t length, size_t* size)
{
    Output out;
    Allocator allocator;
    AstNameTable names(allocator);
    ParseResult parsed = Parser::parse(text, length, names, allocator);
    if (!parsed.errors.empty())
    {
        const ParseError& error = parsed.errors.front();
        out.add('e', error.getLocation().begin.line, error.getMessage());
    }
    else
    {
        tokens(out, text, length, names);
        Functions functions;
        parsed.root->visit(&functions);
        State state(out, functions.known);
        parsed.root->visit(&state);
        LiteralLocals literals;
        parsed.root->visit(&literals);
        Receivers receivers(out, literals);
        parsed.root->visit(&receivers);
    }
    *size = out.bytes.size();
    char* result = static_cast<char*>(malloc(out.bytes.size() + 1));
    memcpy(result, out.bytes.data(), out.bytes.size());
    return result;
}
