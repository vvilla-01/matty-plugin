const path = require('path');
const MinimizerPlugin = require('minimizer-webpack-plugin');
const webpack = require('webpack');

module.exports = {
    entry: './src/index.tsx',
    resolve: {
        extensions: ['.ts', '.tsx', '.js', '.jsx'],
        modules: ['src', 'node_modules'],
    },
    module: {
        rules: [
            {
                // The stylesheet's comments and indentation come out before
                // ts-loader sees it, and nothing else does. The lab's config
                // has the same rule, so the lab runs the CSS that ships.
                // build/check-squeeze.mjs proves the CSS is unchanged.
                test: /styles\.ts$/,
                exclude: /node_modules/,
                enforce: 'pre',
                use: path.resolve(__dirname, '..', 'build', 'squeeze-css-loader.js'),
            },
            {
                test: /\.tsx?$/,
                exclude: /node_modules/,
                use: {
                    loader: 'ts-loader',
                    options: {transpileOnly: true},
                },
            },
        ],
    },

    plugins: [

        // Which sections and settings the settings page registers
        // (src/console/index.tsx).
        new webpack.DefinePlugin({CONSOLE_KEYS: require('../build/console-keys.js')}),
    ],

    // Mattermost provides these on the page; bundling copies would break hooks.
    externals: {
        react: 'React',
        'react-dom': 'ReactDOM',
        redux: 'Redux',
        'react-redux': 'ReactRedux',
        'prop-types': 'PropTypes',
        'react-bootstrap': 'ReactBootstrap',
    },
    output: {
        path: path.join(__dirname, 'dist'),
        publicPath: '/',
        filename: 'main.js',
    },
    performance: {hints: false},
    mode: 'production',

    // Terser, as before webpack 5.114, and not webpack's own new minifier:
    // that of 5.114.5 breaks parts of the panel (build/check-minify.mjs).
    optimization: {minimizer: [new MinimizerPlugin({minify: MinimizerPlugin.terserMinify})]},
};
